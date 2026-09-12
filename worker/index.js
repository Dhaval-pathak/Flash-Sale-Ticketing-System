require('dotenv').config({ path: require('path').resolve(__dirname, '..', '.env') });

const { Pool } = require('pg');
const crypto = require('crypto');

const pool = new Pool({
  connectionString:
    process.env.DATABASE_URL ||
    `postgresql://${process.env.POSTGRES_USER || 'postgres'}:${process.env.POSTGRES_PASSWORD || 'postgres'}@${process.env.POSTGRES_HOST || 'postgres'}:${process.env.POSTGRES_PORT || 5432}/${process.env.POSTGRES_DB || 'ticketing'}`,
});

async function expireReservations() {
  let client;
  try {
    client = await pool.connect();
    await client.query('BEGIN');

    const res = await client.query(
      "SELECT id, event_id, ticket_type, quantity FROM reservations WHERE status = 'PENDING' AND expires_at <= NOW() FOR UPDATE"
    );

    for (const r of res.rows) {
      await client.query("UPDATE reservations SET status = 'EXPIRED' WHERE id = $1", [r.id]);

      await client.query(
        `UPDATE ticket_inventory
         SET remaining_capacity = LEAST(total_capacity, remaining_capacity + $1),
             version = version + 1,
             updated_at = NOW()
         WHERE event_id = $2 AND ticket_type = $3`,
        [r.quantity, r.event_id, r.ticket_type]
      );

      const outboxId = `evt_${crypto.randomBytes(4).toString('hex')}`;
      await client.query(
        `INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload)
         VALUES ($1, 'reservation', $2, 'reservation.expired', $3)`,
        [outboxId, r.id, JSON.stringify({ reservationId: r.id, quantity: r.quantity })]
      );

      console.log(`[Worker] Expired reservation ${r.id} (${r.quantity} ${r.ticket_type} tickets restored)`);
    }

    await client.query('COMMIT');

    if (res.rowCount > 0) {
      console.log(`[Worker] Cycle complete: expired ${res.rowCount} reservation(s)`);
    }
  } catch (err) {
    if (client) {
      try {
        await client.query('ROLLBACK');
      } catch (rollbackErr) {
        console.error('Rollback error:', rollbackErr.message);
      }
    }
    console.error('Error in expiration worker cycle:', err.message || err);
  } finally {
    if (client) {
      client.release();
    }
  }
}

// Initial delay to allow DB startup, then poll every 10 seconds
if (require.main === module) {
  setTimeout(expireReservations, 3000);
  setInterval(expireReservations, 10 * 1000);
}

module.exports = { expireReservations, pool };
