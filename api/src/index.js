require('dotenv').config({ path: require('path').resolve(__dirname, '..', '..', '.env') });

const express = require('express');
const cors = require('cors');
const crypto = require('crypto');
const { Pool } = require('pg');

const app = express();
app.use(cors());
app.use(express.json());

const connectionString =
  process.env.DATABASE_URL ||
  `postgresql://${process.env.POSTGRES_USER || 'postgres'}:${process.env.POSTGRES_PASSWORD || 'postgres'}@${process.env.POSTGRES_HOST || 'postgres'}:${process.env.POSTGRES_PORT || 5432}/${process.env.POSTGRES_DB || 'ticketing'}`;

const pool = new Pool({ connectionString });

// Helper to generate short, clean IDs (e.g. res_9a3f2b1c)
function generateId(prefix = 'res') {
  return `${prefix}_${crypto.randomBytes(4).toString('hex')}`;
}

app.get('/health', (req, res) => {
  res.json({ status: 'ok' });
});

// Admin endpoint to cleanly wipe test data and restore initial inventory
app.post('/api/admin/reset', async (req, res) => {
  const client = await pool.connect();
  try {
    await client.query('BEGIN');
    await client.query('DELETE FROM orders');
    await client.query('DELETE FROM reservations');
    await client.query('DELETE FROM outbox_events');
    await client.query(
      `UPDATE ticket_inventory
       SET remaining_capacity = total_capacity,
           version = 0,
           updated_at = NOW()`
    );
    await client.query('COMMIT');
    res.json({
      success: true,
      message: 'Database reset to clean initial state. All holds and orders cleared, inventory restored to full capacity.'
    });
  } catch (err) {
    await client.query('ROLLBACK');
    console.error('Error resetting database:', err);
    res.status(500).json({ error: 'Failed to reset database' });
  } finally {
    client.release();
  }
});

// List demo users for clean dropdown in UI
app.get('/api/users', async (req, res) => {
  try {
    const { rows } = await pool.query(
      'SELECT id, name, email, is_blocked FROM users ORDER BY created_at ASC'
    );
    res.json(rows);
  } catch (err) {
    console.error('Error fetching users:', err);
    res.status(500).json({ error: 'Failed to fetch users' });
  }
});

// List all active events and ticket inventory with deterministic tier ordering
app.get('/api/events', async (req, res) => {
  try {
    const { rows } = await pool.query(
      'SELECT * FROM event_inventory_view ORDER BY event_id ASC, price DESC'
    );
    res.json(rows);
  } catch (err) {
    console.error('Error fetching events:', err);
    res.status(500).json({ error: 'failed to fetch events' });
  }
});

// Lookup specific event with deterministic tier ordering
app.get('/api/events/:eventId', async (req, res) => {
  try {
    const { rows } = await pool.query(
      'SELECT * FROM event_inventory_view WHERE event_id = $1 ORDER BY price DESC',
      [req.params.eventId]
    );
    if (rows.length === 0) {
      return res.status(404).json({ error: 'Event not found' });
    }
    res.json(rows);
  } catch (err) {
    console.error('Error fetching event details:', err);
    res.status(500).json({ error: 'failed to fetch event details' });
  }
});

// List reservations (optionally filtered by userId) with buyer and event details
app.get('/api/reservations', async (req, res) => {
  try {
    const { userId } = req.query;
    const { rows } = await pool.query(
      `SELECT 
         r.id AS "reservationId",
         r.user_id AS "userId",
         u.name AS "userName",
         u.email AS "userEmail",
         r.event_id AS "eventId",
         e.title AS "eventTitle",
         r.ticket_type AS "ticketType",
         r.quantity,
         ti.price AS "pricePerTicket",
         (ti.price * r.quantity)::numeric(10,2) AS "totalPrice",
         r.status,
         r.expires_at AS "expiresAt",
         r.created_at AS "createdAt"
       FROM reservations r
       JOIN users u ON u.id = r.user_id
       JOIN events e ON e.id = r.event_id
       LEFT JOIN ticket_inventory ti ON ti.event_id = r.event_id AND ti.ticket_type = r.ticket_type
       WHERE ($1::text IS NULL OR r.user_id = $1)
       ORDER BY 
         CASE 
           WHEN r.status = 'PENDING' THEN 1 
           WHEN r.status = 'PAID' THEN 2 
           ELSE 3 
         END, 
         r.created_at DESC
       LIMIT 25`,
      [userId || null]
    );
    res.json(rows);
  } catch (err) {
    console.error('Error fetching reservations list:', err);
    res.status(500).json({ error: 'failed to fetch reservations' });
  }
});

// Lookup reservation by ID
app.get('/api/reservations/:id', async (req, res) => {
  try {
    const { rows } = await pool.query(
      `SELECT r.*, e.title AS event_title, u.name AS user_name, ti.price AS price_per_ticket
       FROM reservations r
       JOIN events e ON e.id = r.event_id
       JOIN users u ON u.id = r.user_id
       LEFT JOIN ticket_inventory ti ON ti.event_id = r.event_id AND ti.ticket_type = r.ticket_type
       WHERE r.id = $1`,
      [req.params.id]
    );
    if (rows.length === 0) {
      return res.status(404).json({ error: 'Reservation not found' });
    }
    res.json(rows[0]);
  } catch (err) {
    console.error('Error fetching reservation:', err);
    res.status(500).json({ error: 'failed to fetch reservation' });
  }
});

// Reserve ticket endpoint with transactional row-level lock
app.post('/api/reserve', async (req, res) => {
  const { userId, eventId, ticketType, quantity, idempotencyKey, expiresInSeconds } = req.body;

  if (!eventId || !ticketType) {
    return res.status(400).json({ error: 'eventId and ticketType are required' });
  }

  const qty = parseInt(quantity, 10) || 1;
  if (qty <= 0) {
    return res.status(400).json({ error: 'quantity must be greater than 0' });
  }

  const expirySeconds = parseInt(expiresInSeconds, 10) || 300;

  // Idempotency check before transaction
  if (idempotencyKey) {
    try {
      const existing = await pool.query(
        'SELECT * FROM reservations WHERE idempotency_key = $1',
        [idempotencyKey]
      );
      if (existing.rowCount > 0) {
        const r = existing.rows[0];
        return res.status(200).json({
          message: 'Reservation retrieved from idempotency key',
          reservationId: r.id,
          userId: r.user_id,
          eventId: r.event_id,
          ticketType: r.ticket_type,
          quantity: r.quantity,
          status: r.status,
          expiresAt: r.expires_at
        });
      }
    } catch (err) {
      console.error('Error checking idempotency key:', err);
    }
  }

  const client = await pool.connect();

  try {
    await client.query('BEGIN');

    // 1. Resolve & validate user
    let uid = userId;
    let userName = 'Demo User';
    if (uid) {
      const userRes = await client.query('SELECT id, name, is_blocked FROM users WHERE id = $1', [uid]);
      if (userRes.rowCount === 0) {
        await client.query('ROLLBACK');
        return res.status(404).json({ error: 'User not found' });
      }
      if (userRes.rows[0].is_blocked) {
        await client.query('ROLLBACK');
        return res.status(403).json({ error: 'User is blocked from purchasing tickets' });
      }
      userName = userRes.rows[0].name;
    } else {
      const userRes = await client.query('SELECT id, name FROM users LIMIT 1');
      if (userRes.rowCount === 0) {
        await client.query('ROLLBACK');
        return res.status(500).json({ error: 'No user configured in database' });
      }
      uid = userRes.rows[0].id;
      userName = userRes.rows[0].name;
    }

    // 2. Validate event existence and sale window
    const eventRes = await client.query(
      'SELECT id, title, status, sale_starts_at, sale_ends_at FROM events WHERE id = $1',
      [eventId]
    );
    if (eventRes.rowCount === 0) {
      await client.query('ROLLBACK');
      return res.status(404).json({ error: 'Event not found' });
    }

    const event = eventRes.rows[0];
    const now = new Date();
    if (new Date(event.sale_starts_at) > now) {
      await client.query('ROLLBACK');
      return res.status(400).json({ error: 'Ticket sale has not started yet' });
    }
    if (new Date(event.sale_ends_at) < now) {
      await client.query('ROLLBACK');
      return res.status(400).json({ error: 'Ticket sale has already ended' });
    }

    // 3. Acquire row-level lock on the target ticket inventory
    const invRes = await client.query(
      `SELECT id, remaining_capacity, price
       FROM ticket_inventory
       WHERE event_id = $1 AND ticket_type = $2
       FOR UPDATE`,
      [eventId, ticketType]
    );

    if (invRes.rowCount === 0) {
      await client.query('ROLLBACK');
      return res.status(404).json({ error: `Ticket type '${ticketType}' not found for this event` });
    }

    const inventory = invRes.rows[0];

    // 4. Verify inventory capacity
    if (inventory.remaining_capacity < qty) {
      await client.query('ROLLBACK');
      return res.status(409).json({
        error: 'Insufficient ticket inventory',
        remaining: inventory.remaining_capacity,
        requested: qty
      });
    }

    // 5. Decrement remaining stock
    await client.query(
      `UPDATE ticket_inventory
       SET remaining_capacity = remaining_capacity - $1,
           version = version + 1,
           updated_at = NOW()
       WHERE id = $2`,
      [qty, inventory.id]
    );

    // 6. Insert pending reservation with clean short ID (e.g. res_8f3a9b1c)
    const reservationId = generateId('res');
    const resInsert = await client.query(
      `INSERT INTO reservations (
         id, user_id, event_id, ticket_type, quantity, status, expires_at, created_at, idempotency_key
       )
       VALUES (
         $1, $2, $3, $4, $5, 'PENDING', NOW() + ($6 * INTERVAL '1 second'), NOW(), $7
       )
       RETURNING id, user_id, event_id, ticket_type, quantity, status, expires_at, created_at`,
      [reservationId, uid, eventId, ticketType, qty, expirySeconds, idempotencyKey || null]
    );

    const reservation = resInsert.rows[0];
    const totalPrice = (parseFloat(inventory.price) * qty).toFixed(2);

    // 7. Write outbox event in the same transaction
    const outboxId = generateId('evt');
    await client.query(
      `INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, created_at)
       VALUES (
         $1,
         'reservation',
         $2,
         'reservation.created',
         $3,
         NOW()
       )`,
      [
        outboxId,
        reservation.id,
        JSON.stringify({
          reservationId: reservation.id,
          userId: reservation.user_id,
          eventId: reservation.event_id,
          ticketType: reservation.ticket_type,
          quantity: reservation.quantity,
          totalPrice,
          expiresAt: reservation.expires_at
        })
      ]
    );

    await client.query('COMMIT');

    return res.status(201).json({
      reservationId: reservation.id,
      userId: reservation.user_id,
      userName,
      eventId: reservation.event_id,
      eventTitle: event.title,
      ticketType: reservation.ticket_type,
      quantity: reservation.quantity,
      pricePerTicket: inventory.price,
      totalPrice,
      status: reservation.status,
      expiresAt: reservation.expires_at
    });
  } catch (err) {
    await client.query('ROLLBACK');
    console.error('Reservation error:', err);

    if (err.code === '23505' && idempotencyKey) {
      try {
        const existing = await pool.query(
          'SELECT * FROM reservations WHERE idempotency_key = $1',
          [idempotencyKey]
        );
        if (existing.rowCount > 0) {
          const r = existing.rows[0];
          return res.status(200).json({
            message: 'Reservation retrieved from idempotency key',
            reservationId: r.id,
            userId: r.user_id,
            eventId: r.event_id,
            ticketType: r.ticket_type,
            quantity: r.quantity,
            status: r.status,
            expiresAt: r.expires_at
          });
        }
      } catch (checkErr) {
        console.error('Idempotency fallback check error:', checkErr);
      }
    }

    return res.status(500).json({ error: 'Failed to complete ticket reservation' });
  } finally {
    client.release();
  }
});

// Checkout and finalize payment for a reservation
app.post('/api/checkout/:reservationId', async (req, res) => {
  const { reservationId } = req.params;
  const { userId, paymentReference, idempotencyKey } = req.body || {};

  if (!reservationId) {
    return res.status(400).json({ error: 'reservationId is required' });
  }

  // Quick idempotency check: If an order already exists for this reservationId, return it directly
  try {
    const existingOrder = await pool.query(
      `SELECT o.*, e.title AS event_title
       FROM orders o
       JOIN events e ON e.id = o.event_id
       WHERE o.reservation_id = $1`,
      [reservationId]
    );
    if (existingOrder.rowCount > 0) {
      const ord = existingOrder.rows[0];
      return res.status(200).json({
        message: 'Order already completed (idempotent)',
        orderId: ord.id,
        reservationId: ord.reservation_id,
        userId: ord.user_id,
        eventId: ord.event_id,
        eventTitle: ord.event_title,
        ticketType: ord.ticket_type,
        quantity: ord.quantity,
        amount: ord.amount,
        status: ord.status,
        createdAt: ord.created_at
      });
    }
  } catch (err) {
    console.error('Error in initial checkout idempotency check:', err);
  }

  const client = await pool.connect();

  try {
    await client.query('BEGIN');

    // 1. Lock the target reservation row
    const resResult = await client.query(
      `SELECT r.*, e.title AS event_title, ti.price AS price_per_ticket
       FROM reservations r
       JOIN events e ON e.id = r.event_id
       JOIN ticket_inventory ti ON ti.event_id = r.event_id AND ti.ticket_type = r.ticket_type
       WHERE r.id = $1
       FOR UPDATE`,
      [reservationId]
    );

    if (resResult.rowCount === 0) {
      await client.query('ROLLBACK');
      return res.status(404).json({ error: 'Reservation not found' });
    }

    const reservation = resResult.rows[0];

    // 2. If user is provided, verify match
    if (userId && reservation.user_id !== userId) {
      await client.query('ROLLBACK');
      return res.status(403).json({ error: 'Reservation belongs to a different user' });
    }

    // 3. Check if already PAID
    if (reservation.status === 'PAID') {
      const orderRes = await client.query('SELECT * FROM orders WHERE reservation_id = $1', [reservationId]);
      await client.query('COMMIT');
      if (orderRes.rowCount > 0) {
        const ord = orderRes.rows[0];
        return res.status(200).json({
          message: 'Order already completed',
          orderId: ord.id,
          reservationId: ord.reservation_id,
          userId: ord.user_id,
          eventId: ord.event_id,
          eventTitle: reservation.event_title,
          ticketType: ord.ticket_type,
          quantity: ord.quantity,
          amount: ord.amount,
          status: ord.status,
          createdAt: ord.created_at
        });
      }
    }

    // 4. Check if reservation is expired or cancelled
    const now = new Date();
    if (reservation.status === 'EXPIRED' || new Date(reservation.expires_at) <= now) {
      await client.query('ROLLBACK');
      return res.status(410).json({
        error: 'Reservation has expired. Tickets have been released back to stock.',
        reservationId: reservation.id,
        expiresAt: reservation.expires_at
      });
    }

    if (reservation.status !== 'PENDING') {
      await client.query('ROLLBACK');
      return res.status(400).json({
        error: `Invalid reservation status for checkout: ${reservation.status}`
      });
    }

    // 5. Generate Order ID and payment reference
    const orderId = generateId('ord');
    const payRef = paymentReference || `pay_${crypto.randomBytes(4).toString('hex')}`;
    const totalAmount = (parseFloat(reservation.price_per_ticket) * reservation.quantity).toFixed(2);

    // 6. Insert Order
    const orderInsert = await client.query(
      `INSERT INTO orders (
         id, reservation_id, user_id, event_id, ticket_type, quantity, amount, status, created_at
       )
       VALUES (
         $1, $2, $3, $4, $5, $6, $7, 'PAID', NOW()
       )
       RETURNING *`,
      [
        orderId,
        reservation.id,
        reservation.user_id,
        reservation.event_id,
        reservation.ticket_type,
        reservation.quantity,
        totalAmount
      ]
    );

    const order = orderInsert.rows[0];

    // 7. Update reservation status to PAID
    await client.query(
      `UPDATE reservations
       SET status = 'PAID',
           paid_at = NOW(),
           payment_reference = $1
       WHERE id = $2`,
      [payRef, reservation.id]
    );

    // 8. Insert outbox event for order.confirmed
    const outboxId = generateId('evt');
    await client.query(
      `INSERT INTO outbox_events (
         id, aggregate_type, aggregate_id, event_type, payload, created_at
       )
       VALUES (
         $1,
         'order',
         $2,
         'order.confirmed',
         $3,
         NOW()
       )`,
      [
        outboxId,
        order.id,
        JSON.stringify({
          orderId: order.id,
          reservationId: reservation.id,
          userId: reservation.user_id,
          eventId: reservation.event_id,
          ticketType: reservation.ticket_type,
          quantity: reservation.quantity,
          amount: totalAmount,
          paymentReference: payRef,
          paidAt: new Date().toISOString()
        })
      ]
    );

    await client.query('COMMIT');

    return res.status(201).json({
      message: 'Checkout successful! Tickets confirmed.',
      orderId: order.id,
      reservationId: reservation.id,
      userId: reservation.user_id,
      eventId: reservation.event_id,
      eventTitle: reservation.event_title,
      ticketType: reservation.ticket_type,
      quantity: reservation.quantity,
      amount: totalAmount,
      paymentReference: payRef,
      status: 'PAID',
      createdAt: order.created_at
    });
  } catch (err) {
    await client.query('ROLLBACK');
    console.error('Checkout error:', err);

    if (err.code === '23505') {
      try {
        const existing = await pool.query(
          'SELECT * FROM orders WHERE reservation_id = $1',
          [reservationId]
        );
        if (existing.rowCount > 0) {
          const ord = existing.rows[0];
          return res.status(200).json({
            message: 'Order already completed (idempotent)',
            orderId: ord.id,
            reservationId: ord.reservation_id,
            status: ord.status,
            amount: ord.amount
          });
        }
      } catch (e) {
        console.error('Error fetching fallback order:', e);
      }
    }

    return res.status(500).json({ error: 'Failed to process payment checkout' });
  } finally {
    client.release();
  }
});

// List orders (optional ?userId=...)
app.get('/api/orders', async (req, res) => {
  try {
    const { userId } = req.query;
    let query = `
      SELECT o.*, e.title AS event_title, u.name AS user_name
      FROM orders o
      JOIN events e ON e.id = o.event_id
      JOIN users u ON u.id = o.user_id
    `;
    const params = [];
    if (userId) {
      query += ` WHERE o.user_id = $1`;
      params.push(userId);
    }
    query += ` ORDER BY o.created_at DESC`;

    const { rows } = await pool.query(query, params);
    res.json(rows);
  } catch (err) {
    console.error('Error fetching orders:', err);
    res.status(500).json({ error: 'Failed to fetch orders' });
  }
});

// Lookup specific order by ID
app.get('/api/orders/:id', async (req, res) => {
  try {
    const { rows } = await pool.query(
      `SELECT o.*, e.title AS event_title, u.name AS user_name
       FROM orders o
       JOIN events e ON e.id = o.event_id
       JOIN users u ON u.id = o.user_id
       WHERE o.id = $1`,
      [req.params.id]
    );
    if (rows.length === 0) {
      return res.status(404).json({ error: 'Order not found' });
    }
    res.json(rows[0]);
  } catch (err) {
    console.error('Error fetching order details:', err);
    res.status(500).json({ error: 'Failed to fetch order details' });
  }
});

// On-demand worker expiration sweep (for testing & demo control)
app.post('/api/worker/expire-now', async (req, res) => {
  const client = await pool.connect();
  try {
    await client.query('BEGIN');

    const expiredRes = await client.query(
      `SELECT id, event_id, ticket_type, quantity
       FROM reservations
       WHERE status = 'PENDING' AND expires_at <= NOW()
       FOR UPDATE`
    );

    const restored = [];

    for (const r of expiredRes.rows) {
      await client.query("UPDATE reservations SET status = 'EXPIRED' WHERE id = $1", [r.id]);

      await client.query(
        `UPDATE ticket_inventory
         SET remaining_capacity = LEAST(total_capacity, remaining_capacity + $1),
             version = version + 1,
             updated_at = NOW()
         WHERE event_id = $2 AND ticket_type = $3`,
        [r.quantity, r.event_id, r.ticket_type]
      );

      const outboxId = generateId('evt');
      await client.query(
        `INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, created_at)
         VALUES ($1, 'reservation', $2, 'reservation.expired', $3, NOW())`,
        [outboxId, r.id, JSON.stringify({ reservationId: r.id, quantity: r.quantity })]
      );

      restored.push({
        reservationId: r.id,
        ticketType: r.ticket_type,
        quantity: r.quantity
      });
    }

    await client.query('COMMIT');

    return res.json({
      message: 'Expiration sweep completed',
      expiredCount: expiredRes.rowCount,
      restored
    });
  } catch (err) {
    await client.query('ROLLBACK');
    console.error('Error during on-demand expiration sweep:', err);
    return res.status(500).json({ error: 'Failed to run expiration sweep' });
  } finally {
    client.release();
  }
});

const port = process.env.API_PORT || 3000;
app.listen(port, () => {
  console.log(`API listening on port ${port}`);
});
