package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.repo.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "degraded",
			"error":  "database unreachable",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.repo.ListUsers(r.Context())
	if err != nil {
		s.logger.Error("failed listing users", "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch users")
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.repo.ListEvents(r.Context())
	if err != nil {
		s.logger.Error("failed listing events", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to fetch events")
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleGetEvent(w http.ResponseWriter, r *http.Request) {
	eventID := chi.URLParam(r, "eventId")
	tiers, err := s.repo.GetEvent(r.Context(), eventID)
	if err != nil {
		s.handleDomainError(w, err, "failed to fetch event details")
		return
	}
	writeJSON(w, http.StatusOK, tiers)
}

func (s *Server) handleListReservations(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("userId")
	items, err := s.repo.ListReservations(r.Context(), userID)
	if err != nil {
		s.logger.Error("failed listing reservations", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to fetch reservations")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleGetReservation(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	res, err := s.repo.GetReservation(r.Context(), id)
	if err != nil {
		s.handleDomainError(w, err, "failed to fetch reservation")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReserve(w http.ResponseWriter, r *http.Request) {
	var req domain.ReserveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}

	if !s.checkRateLimit(r.Context(), w, clientKey(r, req.UserID)) {
		return
	}

	resp, err := s.repo.Reserve(r.Context(), req)
	if err != nil {
		var stockErr *domain.StockConflictError
		if errors.As(err, &stockErr) {
			s.metrics.ReservationsConflict.Add(1)
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":     "Insufficient ticket inventory",
				"remaining": stockErr.Remaining,
				"requested": stockErr.Requested,
			})
			return
		}
		if errors.Is(err, domain.ErrConflict) {
			s.metrics.ReservationsConflict.Add(1)
		}
		s.handleDomainError(w, err, "Failed to complete ticket reservation")
		return
	}

	if resp.Replayed {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	s.metrics.ReservationsTotal.Add(1)
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleCheckout(w http.ResponseWriter, r *http.Request) {
	reservationID := chi.URLParam(r, "reservationId")
	var req domain.CheckoutRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}

	resp, err := s.repo.Checkout(r.Context(), reservationID, req)
	if err != nil {
		s.handleDomainError(w, err, "Failed to process payment checkout")
		return
	}

	if resp.Replayed {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	s.metrics.CheckoutsTotal.Add(1)
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("userId")
	orders, err := s.repo.ListOrders(r.Context(), userID)
	if err != nil {
		s.logger.Error("failed listing orders", "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch orders")
		return
	}
	writeJSON(w, http.StatusOK, orders)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	order, err := s.repo.GetOrder(r.Context(), id)
	if err != nil {
		s.handleDomainError(w, err, "Failed to fetch order details")
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (s *Server) handleExpireNow(w http.ResponseWriter, r *http.Request) {
	res, err := s.repo.ExpirePendingReservations(r.Context())
	if err != nil {
		s.logger.Error("failed expiration sweep", "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to run expiration sweep")
		return
	}
	s.metrics.ExpirationSweeps.Add(1)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRelayNow(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "Outbox relay engine not configured")
		return
	}
	stats, err := s.engine.RelayBatch(r.Context())
	if err != nil {
		s.logger.Error("failed manual outbox relay", "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to relay outbox events")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleListOutbox(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	events, err := s.repo.ListOutbox(r.Context(), limit)
	if err != nil {
		s.logger.Error("failed listing outbox events", "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to fetch outbox events")
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleAdminReset(w http.ResponseWriter, r *http.Request) {
	if err := s.repo.AdminReset(r.Context()); err != nil {
		s.logger.Error("failed resetting database", "error", err)
		writeError(w, http.StatusInternalServerError, "Failed to reset database")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "Database reset to clean initial state. All holds and orders cleared, inventory restored to full capacity.",
	})
}

func (s *Server) handleDomainError(w http.ResponseWriter, err error, fallbackMsg string) {
	switch {
	case errors.Is(err, domain.ErrBadRequest), errors.Is(err, domain.ErrSaleNotActive):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, domain.ErrUserBlocked), errors.Is(err, domain.ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, domain.ErrReservationExpired):
		writeError(w, http.StatusGone, "Reservation has expired. Tickets have been released back to stock.")
	case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrInsufficientStock):
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.logger.Error("internal handler error", "error", err)
		writeError(w, http.StatusInternalServerError, fallbackMsg)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
