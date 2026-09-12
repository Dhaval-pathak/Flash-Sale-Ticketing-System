const { test, describe, before } = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');

const API_BASE = process.env.API_BASE_URL || 'http://localhost:3000';

function request(method, path, body = null) {
  return new Promise((resolve, reject) => {
    const url = new URL(path, API_BASE);
    const payload = body ? JSON.stringify(body) : null;
    const req = http.request(
      url,
      {
        method,
        headers: {
          'Content-Type': 'application/json',
          ...(payload ? { 'Content-Length': Buffer.byteLength(payload) } : {})
        }
      },
      (res) => {
        let data = '';
        res.on('data', (chunk) => (data += chunk));
        res.on('end', () => {
          let parsed;
          try {
            parsed = JSON.parse(data);
          } catch {
            parsed = data;
          }
          resolve({ status: res.statusCode, body: parsed });
        });
      }
    );
    req.on('error', reject);
    if (payload) req.write(payload);
    req.end();
  });
}

describe('Flash-Sale Ticketing System — Automated Test Suite', () => {
  let initialVipStock = 0;
  let eventId = 'evt_demo_concert';
  let userId = 'usr_alice';

  before(async () => {
    // Check API availability
    const health = await request('GET', '/health');
    assert.equal(health.status, 200, 'API /health should return 200');

    // Fetch initial event stock
    const events = await request('GET', '/api/events');
    assert.equal(events.status, 200, '/api/events should return 200');
    assert.ok(Array.isArray(events.body), 'events should be an array');
    const vip = events.body.find((e) => e.ticket_type === 'VIP');
    assert.ok(vip, 'VIP ticket tier must exist');
    initialVipStock = parseInt(vip.remaining_capacity, 10);
    eventId = vip.event_id;
  });

  test('1. Discovery: /api/users returns valid demo accounts', async () => {
    const res = await request('GET', '/api/users');
    assert.equal(res.status, 200);
    assert.ok(Array.isArray(res.body));
    assert.ok(res.body.length >= 2, 'Should have at least 2 users');
    const alice = res.body.find((u) => u.id === 'usr_alice');
    assert.ok(alice, 'usr_alice must exist');
    assert.equal(alice.is_blocked, false);
  });

  test('2. Reservation Flow: valid reservation decrements stock and returns PENDING hold', async () => {
    const res = await request('POST', '/api/reserve', {
      userId,
      eventId,
      ticketType: 'VIP',
      quantity: 1,
      expiresInSeconds: 300
    });

    assert.equal(res.status, 201, 'Should return HTTP 201 Created');
    assert.ok(res.body.reservationId.startsWith('res_'), 'Reservation ID should start with res_');
    assert.equal(res.body.status, 'PENDING');
    assert.equal(res.body.quantity, 1);
    assert.ok(res.body.expiresAt, 'Must include expiresAt timestamp');

    // Verify stock decremented
    const events = await request('GET', '/api/events');
    const vip = events.body.find((e) => e.ticket_type === 'VIP');
    assert.equal(parseInt(vip.remaining_capacity, 10), initialVipStock - 1);
  });

  test('3. Idempotency: resending reservation with same idempotencyKey returns existing hold', async () => {
    const key = `idem_${Date.now()}`;
    const res1 = await request('POST', '/api/reserve', {
      userId,
      eventId,
      ticketType: 'GENERAL',
      quantity: 2,
      idempotencyKey: key
    });
    assert.equal(res1.status, 201);

    const res2 = await request('POST', '/api/reserve', {
      userId,
      eventId,
      ticketType: 'GENERAL',
      quantity: 2,
      idempotencyKey: key
    });
    assert.equal(res2.status, 200, 'Duplicate request should return HTTP 200');
    assert.equal(res2.body.reservationId, res1.body.reservationId, 'Must return same reservation ID');
  });

  test('4. Concurrency Guard: requesting more than remaining stock returns HTTP 409 Conflict', async () => {
    const res = await request('POST', '/api/reserve', {
      userId,
      eventId,
      ticketType: 'VIP',
      quantity: 9999
    });
    assert.equal(res.status, 409, 'Should reject with HTTP 409 Conflict');
    assert.ok(res.body.error.includes('Insufficient ticket inventory'));
  });

  test('5. Checkout Flow: payment confirms reservation into PAID order and stores receipt', async () => {
    // 1. Create a fresh hold
    const reserve = await request('POST', '/api/reserve', {
      userId: 'usr_bob',
      eventId,
      ticketType: 'GENERAL',
      quantity: 1
    });
    assert.equal(reserve.status, 201);
    const holdId = reserve.body.reservationId;

    // 2. Checkout
    const checkout = await request('POST', `/api/checkout/${holdId}`, {
      userId: 'usr_bob',
      paymentReference: 'pay_test_suite_123'
    });
    assert.equal(checkout.status, 201, 'Checkout should return HTTP 201');
    assert.ok(checkout.body.orderId.startsWith('ord_'), 'Order ID should start with ord_');
    assert.equal(checkout.body.status, 'PAID');
    assert.equal(checkout.body.reservationId, holdId);

    // 3. Verify reservation status in DB
    const resCheck = await request('GET', `/api/reservations/${holdId}`);
    assert.equal(resCheck.body.status, 'PAID');

    // 4. Verify order listed under user orders
    const orders = await request('GET', '/api/orders?userId=usr_bob');
    assert.ok(orders.body.some((o) => o.id === checkout.body.orderId));
  });

  test('6. Checkout Idempotency: duplicate checkout calls return existing order safely', async () => {
    // Create hold & checkout
    const reserve = await request('POST', '/api/reserve', {
      userId: 'usr_bob',
      eventId,
      ticketType: 'GENERAL',
      quantity: 1
    });
    const holdId = reserve.body.reservationId;

    const checkout1 = await request('POST', `/api/checkout/${holdId}`, {
      userId: 'usr_bob'
    });
    assert.equal(checkout1.status, 201);

    const checkout2 = await request('POST', `/api/checkout/${holdId}`, {
      userId: 'usr_bob'
    });
    assert.equal(checkout2.status, 200, 'Duplicate checkout should return HTTP 200');
    assert.equal(checkout2.body.orderId, checkout1.body.orderId);
  });

  test('7. Expiration & Restoration: timed-out hold is expired and inventory is fully restored', async () => {
    // Get stock before
    const eventsBefore = await request('GET', '/api/events');
    const vipBefore = parseInt(eventsBefore.body.find((e) => e.ticket_type === 'VIP').remaining_capacity, 10);

    // Create 1-second hold
    const reserve = await request('POST', '/api/reserve', {
      userId: 'usr_charlie',
      eventId,
      ticketType: 'VIP',
      quantity: 1,
      expiresInSeconds: 1
    });
    assert.equal(reserve.status, 201);
    const holdId = reserve.body.reservationId;

    // Stock should be decremented
    const eventsHeld = await request('GET', '/api/events');
    const vipHeld = parseInt(eventsHeld.body.find((e) => e.ticket_type === 'VIP').remaining_capacity, 10);
    assert.equal(vipHeld, vipBefore - 1);

    // Wait 1.5 seconds for hold to expire
    await new Promise((r) => setTimeout(r, 1500));

    // Trigger sweep
    const sweep = await request('POST', '/api/worker/expire-now', {});
    assert.equal(sweep.status, 200);
    assert.ok(sweep.body.expiredCount >= 1, 'Should have expired at least 1 hold');

    // Stock should be restored
    const eventsRestored = await request('GET', '/api/events');
    const vipRestored = parseInt(eventsRestored.body.find((e) => e.ticket_type === 'VIP').remaining_capacity, 10);
    assert.equal(vipRestored, vipBefore, 'Inventory must be restored to original count');

    // Reservation status must be EXPIRED
    const resCheck = await request('GET', `/api/reservations/${holdId}`);
    assert.equal(resCheck.body.status, 'EXPIRED');

    // Checkout on expired reservation must be rejected with 410 Gone
    const checkoutExpired = await request('POST', `/api/checkout/${holdId}`, {
      userId: 'usr_charlie'
    });
    assert.equal(checkoutExpired.status, 410, 'Checkout on expired hold must return HTTP 410 Gone');
  });

  test('8. Deterministic Tier Ordering: /api/events consistently returns VIP first ($99.99) and GENERAL second ($29.99)', async () => {
    // Check multiple consecutive requests
    for (let i = 0; i < 3; i++) {
      const res = await request('GET', '/api/events');
      assert.equal(res.status, 200);
      assert.ok(res.body.length >= 2, 'Should have at least 2 tiers');
      // Verify price descending
      for (let j = 0; j < res.body.length - 1; j++) {
        const currentPrice = parseFloat(res.body[j].price);
        const nextPrice = parseFloat(res.body[j + 1].price);
        assert.ok(
          currentPrice >= nextPrice,
          `Tier ordering must be price DESC: got $${currentPrice} before $${nextPrice}`
        );
      }
      assert.equal(res.body[0].ticket_type, 'VIP', 'First tier must always be VIP');
    }
  });

  test('9. Persistent User Reservations: GET /api/reservations?userId=usr_alice returns buyer details and event title', async () => {
    const res = await request('GET', '/api/reservations?userId=usr_alice');
    assert.equal(res.status, 200);
    assert.ok(Array.isArray(res.body), 'Must return array of reservations');
    assert.ok(res.body.length > 0, 'Alice should have reservations from earlier tests');

    const aliceRes = res.body[0];
    assert.equal(aliceRes.userId, 'usr_alice');
    assert.equal(aliceRes.userName, 'Alice Demo', 'Must join buyer name');
    assert.ok(aliceRes.eventTitle, 'Must include eventTitle');
    assert.ok(aliceRes.totalPrice, 'Must include totalPrice');
    assert.ok(aliceRes.expiresAt, 'Must include expiresAt timestamp');
  });

  test('10. Database Cleanup & Reset: POST /api/admin/reset clears all holds and restores full inventory', async () => {
    const reset = await request('POST', '/api/admin/reset', {});
    assert.equal(reset.status, 200);
    assert.equal(reset.body.success, true);

    // Verify reservations are empty
    const resList = await request('GET', '/api/reservations?userId=usr_alice');
    assert.equal(resList.body.length, 0, 'Alice reservations should be wiped after reset');

    // Verify stock restored to initial capacities (VIP: 10, GENERAL: 100)
    const events = await request('GET', '/api/events');
    const vip = events.body.find((e) => e.ticket_type === 'VIP');
    const gen = events.body.find((e) => e.ticket_type === 'GENERAL');
    assert.equal(parseInt(vip.remaining_capacity, 10), 10, 'VIP stock must be restored to 10');
    assert.equal(parseInt(gen.remaining_capacity, 10), 100, 'GENERAL stock must be restored to 100');
  });
});
