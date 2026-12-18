import React, { useState, useEffect, useMemo } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import {
  ArrowLeft,
  X,
  Zap,
  CreditCard,
  TrendingUp,
  MapPin,
  Info,
  Accessibility
} from 'lucide-react';

export function formatINR(val) {
  const num = parseFloat(val);
  if (Number.isNaN(num)) return '₹0';
  return `₹${num.toLocaleString('en-IN', { maximumFractionDigits: 0 })}`;
}

export default function SeatMapModal({ apiBase, eventId, selectedUser, onClose, onBooked, showToast }) {
  const queryClient = useQueryClient();
  const [selectedShowtimeId, setSelectedShowtimeId] = useState('');
  const [selectedIds, setSelectedIds] = useState([]);

  useEffect(() => {
    setSelectedShowtimeId('');
    setSelectedIds([]);
  }, [eventId]);

  const seatsQuery = useQuery({
    queryKey: ['seats', eventId, selectedShowtimeId],
    queryFn: async () => {
      const qs = selectedShowtimeId ? `?showtimeId=${encodeURIComponent(selectedShowtimeId)}` : '';
      const res = await fetch(`${apiBase}/api/events/${eventId}/seats${qs}`);
      if (!res.ok) throw new Error('Failed to load seat map');
      return res.json();
    },
    refetchInterval: 3500
  });

  const data = seatsQuery.data;
  const activeShowtimeId = selectedShowtimeId || data?.activeShowtimeId || '';

  const bookMutation = useMutation({
    mutationFn: async ({ autoPay, chosenSeats, activeTier }) => {
      const idemKey = `seat_${selectedUser}_${eventId}_${activeShowtimeId}_${Date.now()}`;
      const rRes = await fetch(`${apiBase}/api/reserve`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          userId: selectedUser,
          eventId,
          showtimeId: activeShowtimeId,
          ticketType: activeTier,
          seatIds: chosenSeats,
          idempotencyKey: idemKey
        })
      });
      const rData = await rRes.json();
      if (!rRes.ok) throw new Error(rData.error || 'Could not lock seats');

      if (!autoPay) return { mode: 'hold', resData: rData };

      const cRes = await fetch(`${apiBase}/api/checkout/${rData.reservationId}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          userId: selectedUser,
          paymentReference: `pay_${Math.random().toString(36).slice(2, 9)}`,
          idempotencyKey: `chk_${rData.reservationId}`
        })
      });
      const cData = await cRes.json();
      if (!cRes.ok) throw new Error(cData.error || 'Payment failed');
      return { mode: 'paid', orderData: cData };
    },
    onSuccess: (result, vars) => {
      if (result.mode === 'paid') {
        showToast(`Pass issued! Seats ${vars.chosenLabels.join(', ')} confirmed (${result.orderData.orderId}).`, 'success');
      } else {
        showToast(`Held seats ${vars.chosenLabels.join(', ')} for 5 minutes!`, 'info');
      }
      queryClient.invalidateQueries({ queryKey: ['seats', eventId] });
      onBooked('passes');
      onClose();
    },
    onError: (err) => {
      showToast(err.message, 'error');
      setSelectedIds([]);
      queryClient.invalidateQueries({ queryKey: ['seats', eventId] });
    }
  });

  const event = data?.event;
  const showtimes = data?.showtimes || [];
  const tiers = data?.tiers?.length ? data.tiers : event?.tiers || [];
  const seats = data?.seats || [];

  const activeShowtime = showtimes.find((s) => s.id === activeShowtimeId) || showtimes[0];

  const selectedSeats = useMemo(
    () => seats.filter((s) => selectedIds.includes(s.id)),
    [seats, selectedIds]
  );

  const selectedTier = selectedSeats[0]?.ticketType || '';
  const unitPrice = parseFloat(selectedSeats[0]?.price || '0');
  const totalCost = unitPrice * selectedSeats.length;

  const activeTierObj = tiers.find((t) => t.ticket_type === selectedTier);
  const baseUnitPrice = parseFloat(activeTierObj?.base_price || unitPrice || '0');
  const surgePerSeat = Math.max(0, unitPrice - baseUnitPrice);

  const handleSelectShowtime = (stId) => {
    if (stId === activeShowtimeId) return;
    setSelectedIds([]);
    setSelectedShowtimeId(stId);
  };

  const toggleSeat = (seat) => {
    if (seat.status !== 'AVAILABLE') return;
    if (selectedIds.includes(seat.id)) {
      setSelectedIds((prev) => prev.filter((id) => id !== seat.id));
      return;
    }
    if (selectedTier && seat.ticketType !== selectedTier) {
      setSelectedIds([seat.id]);
      showToast(`Switched selection to ${seat.ticketType} tier`, 'info');
      return;
    }
    if (selectedIds.length >= 6) {
      showToast('Maximum 6 seats per order', 'error');
      return;
    }
    setSelectedIds((prev) => [...prev, seat.id]);
  };

  // Group seats by tier top-to-bottom (VIP -> GOLD -> GENERAL), with highest row letter at top and Row A nearest bottom stage.
  const tiersOrder = ['VIP', 'GOLD', 'GENERAL'];
  const groupedSections = useMemo(() => {
    return tiersOrder
      .map((tierName) => {
        const tierObj = tiers.find((t) => t.ticket_type === tierName);
        const tierSeats = seats.filter((s) => s.ticketType === tierName);
        if (!tierObj || tierSeats.length === 0) return null;

        const rowNames = [...new Set(tierSeats.map((s) => s.rowLabel))].sort((a, b) => b.localeCompare(a));
        const rows = rowNames.map((rowLbl) => {
          const ordered = tierSeats
            .filter((s) => s.rowLabel === rowLbl)
            .sort((a, b) => b.seatNumber - a.seatNumber);

          // Split row into left wing, center block, and right wing aisles matching District layout.
          if (ordered.length >= 14) {
            return {
              rowLbl,
              blocks: [ordered.slice(0, 3), ordered.slice(3, 11), ordered.slice(11)]
            };
          }
          if (ordered.length >= 10) {
            return {
              rowLbl,
              blocks: [ordered.slice(0, 2), ordered.slice(2, 8), ordered.slice(8)]
            };
          }
          return { rowLbl, blocks: [ordered] };
        });

        return { tierName, tierObj, rows };
      })
      .filter(Boolean);
  }, [tiers, seats]);

  const showDate = activeShowtime?.startsAt || event?.startsAt;
  const dateObj = showDate ? new Date(showDate) : null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-sm p-2 sm:p-4"
      onClick={onClose}
    >
      <div
        className="w-full max-w-3xl max-h-[94vh] flex flex-col rounded-2xl overflow-hidden bg-[var(--bg-surface)] text-[var(--text-primary)] border border-[var(--border-subtle)] shadow-2xl"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Top District Header */}
        <div className="px-4 sm:px-6 pt-4 pb-3 border-b border-[var(--border-subtle)] flex items-center justify-between gap-3 shrink-0">
          <div className="flex items-center gap-3 min-w-0">
            <button
              type="button"
              onClick={onClose}
              aria-label="Back to Events"
              className="w-9 h-9 rounded-full flex items-center justify-center text-[var(--text-primary)] hover:bg-[var(--bg-elevated)] transition shrink-0 cursor-pointer"
            >
              <ArrowLeft size={19} />
            </button>
            <div className="min-w-0">
              <h2 className="text-base sm:text-lg font-extrabold tracking-tight truncate">
                {event?.title || 'Loading Show...'}
              </h2>
              <p className="text-xs text-[var(--text-secondary)] flex items-center gap-1.5 truncate">
                <MapPin size={12} className="shrink-0 text-[var(--accent-bright)]" />
                {event ? `${event.venue}, ${event.city}` : 'Fetching venue'}
              </p>
            </div>
          </div>

          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="w-8 h-8 rounded-full flex items-center justify-center bg-[var(--bg-elevated)] border border-[var(--border-subtle)] text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer shrink-0"
          >
            <X size={15} />
          </button>
        </div>

        {/* Date + Interactive DB Showtime / Format Pills */}
        {showtimes.length > 0 && (
          <div className="px-4 sm:px-6 py-3 border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)]/45 flex items-center gap-3 overflow-x-auto shrink-0">
            {dateObj && (
              <div className="pr-3 border-r border-[var(--border-subtle)] shrink-0 text-left">
                <div className="text-[11px] font-semibold text-[var(--text-muted)] uppercase">
                  {dateObj.toLocaleDateString('en-IN', { weekday: 'short' })}
                </div>
                <div className="text-xs sm:text-sm font-extrabold whitespace-nowrap">
                  {dateObj.toLocaleDateString('en-IN', { day: '2-digit', month: 'short' })}
                </div>
              </div>
            )}

            <div className="flex items-center gap-2.5">
              {showtimes.map((st) => {
                const isActive = st.id === activeShowtimeId;
                return (
                  <button
                    key={st.id}
                    type="button"
                    onClick={() => handleSelectShowtime(st.id)}
                    className={`px-4 py-2 rounded-xl border text-center transition shrink-0 cursor-pointer ${
                      isActive
                        ? 'bg-[var(--bg-surface)] border-[var(--text-primary)] text-[var(--text-primary)] shadow-sm'
                        : 'bg-[var(--bg-surface)]/50 border-[var(--border-subtle)] text-[var(--text-secondary)] hover:border-[var(--border-strong)]'
                    }`}
                  >
                    <div className="text-xs sm:text-sm font-extrabold leading-tight whitespace-nowrap">
                      {st.slotLabel}
                    </div>
                    <div className="text-[10px] font-bold tracking-wider text-[var(--text-muted)] uppercase mt-0.5">
                      {st.formatLabel}
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        )}

        {/* Scrollable District Seat Grid + Bottom Curved Stage */}
        <div className="flex-1 overflow-y-auto overflow-x-auto px-3 sm:px-6 py-4 space-y-5">
          {seatsQuery.isPending || !data ? (
            <div className="py-20 text-center text-sm text-[var(--text-muted)]">
              Loading live arena layout...
            </div>
          ) : (
            <>
              <div className="min-w-[540px] space-y-5">
                {groupedSections.map(({ tierName, tierObj, rows }) => (
                  <div key={tierName} className="space-y-2.5">
                    {/* Centered Tier Price Header */}
                    <div className="flex items-center justify-center gap-3">
                      <span className="h-px flex-1 max-w-[120px] bg-[var(--border-subtle)]" />
                      <div className="inline-flex items-center gap-2 text-xs font-extrabold tracking-wide text-[var(--text-secondary)]">
                        <span>
                          {tierName}: {formatINR(tierObj.price)}
                        </span>
                        {tierObj.surge_pct > 0 && (
                          <span className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-full text-[10px] font-bold bg-[var(--warning-soft)] text-[var(--warning)]">
                            <TrendingUp size={10} /> +{tierObj.surge_pct}%
                          </span>
                        )}
                        <span className="text-[10px] font-mono font-medium text-[var(--text-muted)]">
                          ({tierObj.remaining_capacity} left)
                        </span>
                      </div>
                      <span className="h-px flex-1 max-w-[120px] bg-[var(--border-subtle)]" />
                    </div>

                    {/* Rows */}
                    <div className="space-y-1.5">
                      {rows.map(({ rowLbl, blocks }) => (
                        <div key={rowLbl} className="flex items-center gap-2">
                          <span className="w-5 text-[11px] font-bold font-mono text-[var(--text-muted)] sticky left-0 bg-[var(--bg-surface)] py-1 z-10 shrink-0">
                            {rowLbl}
                          </span>
                          <div className="flex-1 flex items-center justify-center gap-4 sm:gap-6">
                            {blocks.map((block, bIdx) => (
                              <div key={bIdx} className="flex items-center gap-1 sm:gap-1.5">
                                {block.map((seat) => {
                                  const isSel = selectedIds.includes(seat.id);
                                  const isOccupied = seat.status !== 'AVAILABLE';
                                  const isBest = seat.isBestSeat && !isOccupied;

                                  let seatCls =
                                    'border-[var(--border-strong)] bg-transparent text-[var(--text-primary)] hover:border-violet-400 hover:bg-violet-500/10 cursor-pointer';
                                  if (isOccupied) {
                                    seatCls =
                                      'border-[var(--border-subtle)] bg-[var(--bg-elevated)]/60 text-[var(--text-muted)] opacity-55 cursor-not-allowed';
                                  } else if (isSel) {
                                    seatCls =
                                      'border-violet-400 bg-violet-600 text-white shadow-[0_0_14px_rgba(124,58,237,0.6)] scale-105 cursor-pointer';
                                  } else if (isBest) {
                                    seatCls =
                                      'border-sky-400/80 bg-sky-500/10 text-[var(--text-primary)] shadow-[inset_0_0_10px_rgba(56,189,248,0.45)] hover:border-sky-300 cursor-pointer';
                                  }

                                  return (
                                    <button
                                      key={seat.id}
                                      type="button"
                                      disabled={isOccupied}
                                      onClick={() => toggleSeat(seat)}
                                      title={`${seat.label} (${seat.ticketType}) · ${seat.status}${seat.isBestSeat ? ' · Best View' : ''} · ${formatINR(seat.price)}`}
                                      className={`w-7 h-7 sm:w-[30px] sm:h-[30px] rounded-[7px] border text-[10px] font-semibold flex items-center justify-center transition ${seatCls}`}
                                    >
                                      {isOccupied ? (
                                        <X size={11} strokeWidth={2.5} />
                                      ) : seat.seatKind === 'ACCESSIBLE' ? (
                                        <Accessibility size={13} />
                                      ) : (
                                        seat.seatNumber
                                      )}
                                    </button>
                                  );
                                })}
                              </div>
                            ))}
                          </div>
                        </div>
                      ))}
                    </div>
                  </div>
                ))}

                {/* 3D Perspective Curved Stage / Screen at Bottom */}
                <div className="pt-4 pb-1 flex flex-col items-center gap-2">
                  <svg
                    viewBox="0 0 420 42"
                    className="w-full max-w-md h-8 drop-shadow-[0_-4px_14px_rgba(124,58,237,0.4)]"
                    aria-hidden="true"
                  >
                    <defs>
                      <linearGradient id="stageArc" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="0%" stopColor="#6d28d9" stopOpacity="0.85" />
                        <stop offset="100%" stopColor="#31105f" stopOpacity="0.95" />
                      </linearGradient>
                    </defs>
                    <path
                      d="M 28 8 Q 210 22 392 8 L 408 32 Q 210 42 12 32 Z"
                      fill="url(#stageArc)"
                      stroke="#8b5cf6"
                      strokeOpacity="0.65"
                      strokeWidth="1.2"
                    />
                  </svg>
                  <span className="text-[11px] font-extrabold tracking-[0.24em] text-violet-400 uppercase">
                    STAGE THIS WAY
                  </span>
                </div>
              </div>

              {/* 4-Item District Legend */}
              <div className="pt-3 border-t border-[var(--border-subtle)] flex items-center justify-center flex-wrap gap-5 sm:gap-7 text-xs font-medium text-[var(--text-secondary)]">
                <span className="inline-flex items-center gap-2" title="Center viewing seats with optimal stage & audio alignment">
                  <span className="w-5 h-5 rounded-[6px] border border-sky-400/80 bg-sky-500/10 shadow-[inset_0_0_8px_rgba(56,189,248,0.45)]" />
                  Best Seats
                  <Info size={13} className="text-[var(--text-muted)]" />
                </span>
                <span className="inline-flex items-center gap-2">
                  <span className="w-5 h-5 rounded-[6px] border border-[var(--border-strong)] bg-transparent" />
                  Available
                </span>
                <span className="inline-flex items-center gap-2">
                  <span className="w-5 h-5 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]/60 flex items-center justify-center text-[var(--text-muted)]">
                    <X size={10} />
                  </span>
                  Occupied
                </span>
                <span className="inline-flex items-center gap-2">
                  <span className="w-5 h-5 rounded-[6px] border border-violet-400 bg-violet-600 shadow-[0_0_10px_rgba(124,58,237,0.5)]" />
                  Selected
                </span>
              </div>
            </>
          )}
        </div>

        {/* Sticky Checkout Summary Bar */}
        <div className="px-4 sm:px-6 py-3.5 border-t border-[var(--border-subtle)] bg-[var(--bg-elevated)]/90 flex flex-wrap items-center justify-between gap-3 shrink-0">
          {selectedSeats.length > 0 ? (
            <>
              <div className="space-y-0.5">
                <div className="text-xs font-bold flex items-center gap-1.5 flex-wrap">
                  <span>
                    {selectedSeats.length} Seat{selectedSeats.length > 1 ? 's' : ''} ({selectedTier})
                  </span>
                  <span className="font-mono text-[var(--accent-bright)]">
                    {selectedSeats.map((s) => s.label).join(', ')}
                  </span>
                  {activeShowtime && (
                    <span className="text-[11px] font-medium text-[var(--text-muted)]">
                      · {activeShowtime.slotLabel}
                    </span>
                  )}
                </div>
                <div className="text-xs text-[var(--text-secondary)]">
                  Base {formatINR(baseUnitPrice)}
                  {surgePerSeat > 0 ? ` + Surge ${formatINR(surgePerSeat)}` : ''} × {selectedSeats.length} ={' '}
                  <strong className="text-sm text-[var(--text-primary)]">{formatINR(totalCost)}</strong>
                </div>
              </div>

              <div className="flex items-center gap-2.5">
                <button
                  type="button"
                  disabled={bookMutation.isPending}
                  onClick={() =>
                    bookMutation.mutate({
                      autoPay: false,
                      chosenSeats: selectedSeats.map((s) => s.id),
                      chosenLabels: selectedSeats.map((s) => s.label),
                      activeTier: selectedTier
                    })
                  }
                  className="inline-flex items-center gap-1.5 px-3.5 py-2.5 rounded-xl text-xs font-semibold bg-[var(--bg-surface)] border border-[var(--border-subtle)] hover:bg-[var(--bg-hover)] transition cursor-pointer disabled:opacity-50"
                >
                  <Zap size={14} className="text-[var(--warning)]" /> Hold 5m
                </button>
                <button
                  type="button"
                  disabled={bookMutation.isPending}
                  onClick={() =>
                    bookMutation.mutate({
                      autoPay: true,
                      chosenSeats: selectedSeats.map((s) => s.id),
                      chosenLabels: selectedSeats.map((s) => s.label),
                      activeTier: selectedTier
                    })
                  }
                  className="inline-flex items-center gap-1.5 px-4 py-2.5 rounded-xl text-xs font-semibold bg-gradient-to-r from-violet-600 to-indigo-600 text-white hover:opacity-95 transition cursor-pointer disabled:opacity-50 shadow-lg shadow-violet-600/25"
                >
                  <CreditCard size={14} /> {bookMutation.isPending ? 'Locking...' : `Pay & Go (${formatINR(totalCost)})`}
                </button>
              </div>
            </>
          ) : (
            <div className="w-full text-center text-xs text-[var(--text-muted)]">
              Tap up to 6 available seats to lock them at live pricing and check out.
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
