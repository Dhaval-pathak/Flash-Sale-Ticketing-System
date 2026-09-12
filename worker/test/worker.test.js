const { test, describe, after } = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('crypto');
const { expireReservations, pool } = require('../index');

describe('Worker Module — Expiration Unit Tests', () => {
  after(async () => {
    await pool.end();
  });

  test('1. expireReservations() expires timed-out holds and restores inventory', async () => {
    const resId = `res_wrk_exp_${crypto.randomBytes(3).toString('hex')}`;
    const eventId = 'evt_demo_concert';
    const ticketType = 'GENERAL';
    const quantity = 3;

    // Get inventory before
    const beforeInv = await pool.query(
      'SELECT remaining_capacity FROM ticket_inventory WHERE event_id = $1 AND ticket_type = $2',
      [eventId, ticketType]
    );
    const initialCap = beforeInv.rows[0].remaining_capacity;

    // Decrement capacity to simulate hold
    await pool.query(
      'UPDATE ticket_inventory SET remaining_capacity = remaining_capacity - $1 WHERE event_id = $2 AND ticket_type = $3',
      [quantity, eventId, ticketType]
    );

    // Insert already expired reservation (10 seconds ago)
    await pool.query(
      `INSERT INTO reservations (id, user_id, event_id, ticket_type, quantity, status, expires_at, created_at)
       VALUES ($1, 'usr_alice', $2, $3, $4, 'PENDING', NOW() - INTERVAL '10 seconds', NOW() - INTERVAL '15 seconds')`,
      [resId, eventId, ticketType, quantity]
    );

    // Run worker expiration cycle
    await expireReservations();

    // Check reservation status in DB
    const resRow = await pool.query('SELECT status FROM reservations WHERE id = $1', [resId]);
    assert.equal(resRow.rows[0]?.status, 'EXPIRED', 'Reservation status must be updated to EXPIRED');

    // Check inventory capacity restored
    const afterInv = await pool.query(
      'SELECT remaining_capacity FROM ticket_inventory WHERE event_id = $1 AND ticket_type = $2',
      [eventId, ticketType]
    );
    assert.equal(
      afterInv.rows[0].remaining_capacity,
      initialCap,
      'Inventory capacity must be restored to initial count'
    );

    // Check outbox event
    const outboxRow = await pool.query(
      "SELECT event_type FROM outbox_events WHERE aggregate_id = $1 AND event_type = 'reservation.expired'",
      [resId]
    );
    assert.equal(outboxRow.rowCount, 1, 'reservation.expired outbox event must be created');
  });

  test('2. expireReservations() does NOT touch active pending holds', async () => {
    const resId = `res_wrk_act_${crypto.randomBytes(3).toString('hex')}`;
    const eventId = 'evt_demo_concert';
    const ticketType = 'VIP';
    const quantity = 1;

    // Insert active reservation expiring in 10 minutes
    await pool.query(
      `INSERT INTO reservations (id, user_id, event_id, ticket_type, quantity, status, expires_at, created_at)
       VALUES ($1, 'usr_bob', $2, $3, $4, 'PENDING', NOW() + INTERVAL '10 minutes', NOW())`,
      [resId, eventId, ticketType, quantity]
    );

    // Run worker expiration cycle
    await expireReservations();

    // Check reservation status remains PENDING
    const resRow = await pool.query('SELECT status FROM reservations WHERE id = $1', [resId]);
    assert.equal(resRow.rows[0]?.status, 'PENDING', 'Active reservation must remain PENDING');
  });
});
