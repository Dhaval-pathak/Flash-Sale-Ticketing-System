import React, { useState, useEffect, useMemo } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import {
  Search,
  MapPin,
  Calendar,
  TrendingUp,
  Clock,
  CheckCircle2,
  AlertCircle,
  CreditCard,
  ShieldCheck,
  Ticket,
  Wrench,
  RefreshCw,
  Sparkles,
  ArrowUpDown,
  Copy
} from 'lucide-react';
import Navbar from './components/Navbar';
import SeatMapModal, { formatINR } from './components/SeatMapModal';
import TelemetryView from './components/TelemetryView';
import AdminView from './components/AdminView';

const API_BASE = 'http://localhost:3000';

async function fetchJSON(url) {
  const res = await fetch(url);
  if (!res.ok) {
    const err = new Error(`HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return res.json();
}

export default function App() {
  const queryClient = useQueryClient();

  const [selectedUser, setSelectedUser] = useState('usr_alice');
  const [activeTab, setActiveTab] = useState('discover');
  const [themeMode, setThemeMode] = useState(() => localStorage.getItem('stagedrop_theme') || 'system');

  const [categoryFilter, setCategoryFilter] = useState('All');
  const [cityFilter, setCityFilter] = useState('All Cities');
  const [sortBy, setSortBy] = useState('soonest');
  const [searchQuery, setSearchQuery] = useState('');
  const [seatModalEventId, setSeatModalEventId] = useState(null);
  const [toast, setToast] = useState(null);

  useEffect(() => {
    localStorage.setItem('stagedrop_theme', themeMode);
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const apply = () => {
      const resolved = themeMode === 'system' ? (mq.matches ? 'dark' : 'light') : themeMode;
      document.documentElement.setAttribute('data-theme', resolved);
    };
    apply();
    mq.addEventListener('change', apply);
    return () => mq.removeEventListener('change', apply);
  }, [themeMode]);

  const showToast = (msg, type = 'success') => {
    setToast({ msg, type });
    setTimeout(() => setToast(null), 4000);
  };

  const healthQuery = useQuery({
    queryKey: ['health'],
    queryFn: () => fetchJSON(`${API_BASE}/health`),
    refetchInterval: 4000,
    retry: 0
  });

  const apiOnline = Boolean(healthQuery.isSuccess && healthQuery.data?.status === 'ok');
  const isMaintenance = healthQuery.isError || (healthQuery.isFetched && !apiOnline);

  const usersQuery = useQuery({
    queryKey: ['users'],
    queryFn: () => fetchJSON(`${API_BASE}/api/users`),
    enabled: apiOnline,
    placeholderData: [
      { id: 'usr_alice', name: 'Aarav Mehta', email: 'aarav.mehta@stagedrop.in' },
      { id: 'usr_bob', name: 'Rohan Kapoor', email: 'rohan.kapoor@stagedrop.in' },
      { id: 'usr_charlie', name: 'Meera Nair', email: 'meera.nair@stagedrop.in' }
    ]
  });

  const catalogQuery = useQuery({
    queryKey: ['catalog'],
    queryFn: () => fetchJSON(`${API_BASE}/api/catalog`),
    enabled: apiOnline,
    refetchInterval: apiOnline ? 4000 : false
  });

  const reservationsQuery = useQuery({
    queryKey: ['reservations', selectedUser],
    queryFn: () => fetchJSON(`${API_BASE}/api/reservations?userId=${selectedUser}`),
    enabled: apiOnline,
    refetchInterval: apiOnline ? 4000 : false
  });

  const ordersQuery = useQuery({
    queryKey: ['orders', selectedUser],
    queryFn: () => fetchJSON(`${API_BASE}/api/orders?userId=${selectedUser}`),
    enabled: apiOnline,
    refetchInterval: apiOnline ? 4000 : false
  });

  const invalidateAll = () => {
    queryClient.invalidateQueries({ queryKey: ['catalog'] });
    queryClient.invalidateQueries({ queryKey: ['reservations'] });
    queryClient.invalidateQueries({ queryKey: ['orders'] });
  };

  const checkoutMutation = useMutation({
    mutationFn: async (reservationId) => {
      const res = await fetch(`${API_BASE}/api/checkout/${reservationId}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          userId: selectedUser,
          paymentReference: `pay_${Math.random().toString(36).slice(2, 8)}`,
          idempotencyKey: `chk_${Date.now()}`
        })
      });
      const data = await res.json();
      if (!res.ok) {
        const err = new Error(data.error || 'Checkout failed');
        err.status = res.status;
        throw err;
      }
      return data;
    },
    onSuccess: (data) => {
      showToast(`Confirmed! Your digital pass (${data.orderId}) is ready.`, 'success');
      invalidateAll();
    },
    onError: (err) => {
      if (err.status === 410) {
        showToast("Time's up on that hold — those seats are back up for grabs.", 'error');
      } else {
        showToast(err.message || 'Could not complete checkout right now', 'error');
      }
      invalidateAll();
    }
  });

  const users = usersQuery.data || [];
  const catalog = catalogQuery.data || [];
  const reservations = reservationsQuery.data || [];
  const orders = ordersQuery.data || [];

  const categories = ['All', ...new Set(catalog.map((e) => e.category))];
  const cities = ['All Cities', ...new Set(catalog.map((e) => e.city))];

  const filteredEvents = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    const list = catalog.filter((ev) => {
      const matchCat = categoryFilter === 'All' || ev.category === categoryFilter;
      const matchCity = cityFilter === 'All Cities' || ev.city === cityFilter;
      const matchQ = !q || ev.title.toLowerCase().includes(q) || ev.city.toLowerCase().includes(q) || ev.venue.toLowerCase().includes(q);
      return matchCat && matchCity && matchQ;
    });

    return [...list].sort((a, b) => {
      if (sortBy === 'price_asc') return parseFloat(a.lowestPrice) - parseFloat(b.lowestPrice);
      if (sortBy === 'filling') return a.totalRemaining / (a.totalCapacity || 1) - b.totalRemaining / (b.totalCapacity || 1);
      return new Date(a.startsAt).getTime() - new Date(b.startsAt).getTime();
    });
  }, [catalog, categoryFilter, cityFilter, searchQuery, sortBy]);

  const spotlightEvent = useMemo(
    () => catalog.find((e) => e.eventId === 'evt_diljit_blr') || catalog[0] || null,
    [catalog]
  );

  const pendingHolds = reservations.filter((r) => r.status === 'PENDING');
  const activeBuyer = users.find((u) => u.id === selectedUser) || { name: selectedUser };

  return (
    <div className="min-h-screen">
      {toast && (
        <div
          className={`fixed bottom-4 right-4 left-4 sm:left-auto z-50 flex items-center gap-2.5 px-4 py-3 rounded-xl bg-[var(--bg-surface)] border shadow-2xl text-xs font-semibold ${
            toast.type === 'error'
              ? 'border-rose-500/60 text-rose-400'
              : toast.type === 'info'
              ? 'border-amber-500/60 text-amber-400'
              : 'border-sky-500/60 text-sky-400'
          }`}
        >
          {toast.type === 'error' ? <AlertCircle size={16} /> : <CheckCircle2 size={16} />}
          <span className="text-[var(--text-primary)]">{toast.msg}</span>
        </div>
      )}

      <Navbar
        activeTab={activeTab}
        setActiveTab={setActiveTab}
        users={users}
        selectedUser={selectedUser}
        onSelectUser={setSelectedUser}
        themeMode={themeMode}
        onChangeTheme={setThemeMode}
        apiOnline={apiOnline}
        passesCount={pendingHolds.length + orders.length}
      />

      <main className="max-w-5xl mx-auto px-3 sm:px-6 py-5 sm:py-7 pb-14 space-y-6 sm:space-y-7">
        {isMaintenance ? (
          <section className="max-w-lg mx-auto my-8 sm:my-10 p-7 sm:p-10 rounded-2xl bg-[var(--bg-surface)] border border-[var(--border-subtle)] shadow-xl text-center flex flex-col items-center gap-4">
            <div className="w-14 h-14 rounded-2xl bg-[var(--warning-soft)] text-[var(--warning)] flex items-center justify-center">
              <Wrench size={26} />
            </div>
            <span className="px-3 py-1 rounded-full text-[11px] font-bold bg-[var(--warning-soft)] text-[var(--warning)] tracking-wide">
              WE&apos;LL BE RIGHT BACK
            </span>
            <h1 className="text-xl sm:text-2xl font-extrabold tracking-tight">StageDrop is taking a quick breather</h1>
            <p className="text-xs sm:text-sm text-[var(--text-secondary)] max-w-md leading-relaxed">
              Our booking desk is briefly offline for quick tune-ups. Any tickets you&apos;ve held or passes you&apos;ve booked are completely safe—we&apos;ll reconnect you automatically in a moment.
            </p>
            <button
              onClick={() => healthQuery.refetch()}
              disabled={healthQuery.isFetching}
              className="mt-2 inline-flex items-center gap-2 px-5 py-2.5 rounded-xl text-xs font-semibold bg-gradient-to-r from-rose-500 to-orange-500 text-white hover:opacity-95 transition disabled:opacity-50 cursor-pointer"
            >
              <RefreshCw size={14} className={healthQuery.isFetching ? 'animate-spin' : ''} />
              {healthQuery.isFetching ? 'Reconnecting...' : 'Try Again Now'}
            </button>
          </section>
        ) : (
          <>
            {activeTab === 'discover' && (
              <>
                {/* Featured Drop Spotlight Banner */}
                {spotlightEvent && (
                  <section
                    style={{ background: spotlightEvent.posterGradient }}
                    className="relative overflow-hidden rounded-2xl p-4 sm:p-7 text-white shadow-xl flex flex-col md:flex-row md:items-center justify-between gap-4 sm:gap-5"
                  >
                    {spotlightEvent.imageUrl && (
                      <img
                        src={spotlightEvent.imageUrl}
                        alt={spotlightEvent.title}
                        className="absolute inset-0 w-full h-full object-cover opacity-45 mix-blend-luminosity pointer-events-none"
                      />
                    )}
                    <div className="absolute inset-0 bg-gradient-to-r from-slate-950/90 via-slate-950/65 to-slate-950/35 pointer-events-none" />
                    <div className="relative z-10 space-y-2 max-w-xl">
                      <div className="inline-flex items-center gap-2 px-3 py-1 rounded-full bg-black/40 backdrop-blur-sm text-[11px] font-bold tracking-wide uppercase">
                        <span className="w-2 h-2 rounded-full bg-amber-400 animate-pulse" />
                        <Sparkles size={12} className="text-amber-400" /> Spotlight · {spotlightEvent.city}
                      </div>
                      <h2 className="text-xl sm:text-3xl font-extrabold tracking-tight leading-tight">
                        {spotlightEvent.title}
                      </h2>
                      <p className="text-xs sm:text-sm text-white/90 leading-relaxed">
                        {spotlightEvent.description}
                      </p>
                      <div className="flex flex-wrap items-center gap-3 sm:gap-4 pt-1 text-xs text-white/90 font-medium">
                        <span className="inline-flex items-center gap-1.5">
                          <MapPin size={13} className="text-rose-400" /> {spotlightEvent.venue}
                        </span>
                        <span className="inline-flex items-center gap-1.5">
                          <Calendar size={13} className="text-amber-400" />
                          {new Date(spotlightEvent.startsAt).toLocaleDateString('en-IN', { weekday: 'short', day: 'numeric', month: 'short' })}
                        </span>
                      </div>
                    </div>

                    <div className="relative z-10 shrink-0 bg-black/45 backdrop-blur-md border border-white/20 rounded-2xl p-3.5 sm:p-4 sm:min-w-[210px] space-y-2.5 sm:space-y-3">
                      <div className="flex items-center justify-between text-xs gap-4">
                        <span className="text-white/80">Starts from</span>
                        <span className="font-mono font-bold text-amber-300">
                          {spotlightEvent.totalRemaining} seats left
                        </span>
                      </div>
                      <div className="text-xl sm:text-2xl font-extrabold">{formatINR(spotlightEvent.lowestPrice)}</div>
                      <button
                        onClick={() => setSeatModalEventId(spotlightEvent.eventId)}
                        className="w-full inline-flex items-center justify-center gap-2 px-4 py-2.5 rounded-xl bg-gradient-to-r from-rose-500 to-orange-500 text-white font-bold text-xs hover:opacity-95 transition cursor-pointer shadow-lg shadow-rose-500/25"
                      >
                        <Ticket size={14} /> Select Seats Now
                      </button>
                    </div>
                  </section>
                )}

                {/* Search, City & Category Filters */}
                <section className="rounded-2xl p-4 sm:p-5 bg-[var(--bg-surface)] border border-[var(--border-subtle)] shadow-sm space-y-3.5 sm:space-y-4">
                  <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
                    <div>
                      <h1 className="text-base sm:text-xl font-extrabold tracking-tight">
                        All Live Experiences ({filteredEvents.length})
                      </h1>
                      <p className="text-xs text-[var(--text-secondary)]">
                        Pick a show to explore live seat availability and instant passes.
                      </p>
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <div className="relative w-full sm:w-56">
                        <Search size={14} className="absolute left-3 top-2.5 text-[var(--text-muted)]" />
                        <input
                          placeholder="Search artist, venue..."
                          value={searchQuery}
                          onChange={(e) => setSearchQuery(e.target.value)}
                          className="pl-8 pr-3 py-2 w-full rounded-xl text-xs bg-[var(--bg-elevated)] text-[var(--text-primary)] border border-[var(--border-subtle)] focus:border-[var(--accent)] outline-none"
                        />
                      </div>

                      <select
                        aria-label="Filter by City"
                        value={cityFilter}
                        onChange={(e) => setCityFilter(e.target.value)}
                        className="flex-1 sm:flex-none px-3 py-2 rounded-xl text-xs font-semibold bg-[var(--bg-elevated)] text-[var(--text-primary)] border border-[var(--border-subtle)] focus:border-[var(--accent)] outline-none cursor-pointer"
                      >
                        {cities.map((c) => (
                          <option key={c} value={c}>{c}</option>
                        ))}
                      </select>

                      <div className="relative flex-1 sm:flex-none flex items-center">
                        <ArrowUpDown size={13} className="absolute left-2.5 text-[var(--text-muted)] pointer-events-none" />
                        <select
                          aria-label="Sort Events"
                          value={sortBy}
                          onChange={(e) => setSortBy(e.target.value)}
                          className="w-full sm:w-auto pl-7 pr-3 py-2 rounded-xl text-xs font-semibold bg-[var(--bg-elevated)] text-[var(--text-primary)] border border-[var(--border-subtle)] focus:border-[var(--accent)] outline-none cursor-pointer"
                        >
                          <option value="soonest">Soonest</option>
                          <option value="price_asc">Lowest Price</option>
                          <option value="filling">Filling Fast</option>
                        </select>
                      </div>
                    </div>
                  </div>

                  <div className="flex items-center gap-2 overflow-x-auto no-scrollbar sm:flex-wrap pb-0.5 sm:pb-0">
                    {categories.map((cat) => {
                      const catCount = cat === 'All' ? catalog.length : catalog.filter((c) => c.category === cat).length;
                      return (
                        <button
                          key={cat}
                          onClick={() => setCategoryFilter(cat)}
                          className={`px-3.5 py-1.5 rounded-full text-xs font-semibold transition shrink-0 cursor-pointer ${
                            categoryFilter === cat
                              ? 'bg-[var(--accent)] text-white'
                              : 'bg-[var(--bg-elevated)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
                          }`}
                        >
                          {cat} ({catCount})
                        </button>
                      );
                    })}
                  </div>
                </section>

                {/* Mobile Horizontal Snap Slider / Desktop Grid */}
                {catalogQuery.isPending ? (
                  <section className="flex overflow-x-auto gap-4 pb-2 sm:grid sm:grid-cols-2 lg:grid-cols-3 sm:overflow-visible no-scrollbar">
                    {[1, 2, 3, 4, 5, 6].map((n) => (
                      <div key={n} className="w-[84vw] max-w-[320px] shrink-0 sm:w-auto sm:max-w-none h-64 rounded-2xl bg-[var(--bg-surface)] border border-[var(--border-subtle)] animate-pulse" />
                    ))}
                  </section>
                ) : (
                  <div className="space-y-2">
                    <div className="sm:hidden flex items-center justify-between text-[11px] font-semibold text-[var(--text-muted)] px-1">
                      <span>Swipe cards horizontally</span>
                      <span>{filteredEvents.length} shows →</span>
                    </div>
                    <section className="flex overflow-x-auto snap-x snap-mandatory gap-4 pb-2 -mx-3 px-3 sm:mx-0 sm:px-0 sm:grid sm:grid-cols-2 lg:grid-cols-3 sm:gap-5 sm:overflow-visible no-scrollbar">
                      {filteredEvents.map((ev) => {
                        const maxSurge = Math.max(...ev.tiers.map((t) => t.surge_pct || 0), 0);
                        const soldOut = ev.totalRemaining <= 0;
                        const pctLeft = ev.totalCapacity > 0 ? Math.max(0, Math.min(100, Math.round((ev.totalRemaining / ev.totalCapacity) * 100))) : 0;
                        const barCls = pctLeft <= 20 ? 'bg-rose-500' : pctLeft <= 50 ? 'bg-amber-500' : 'bg-sky-500';
                        return (
                          <article
                            key={ev.eventId}
                            className="w-[84vw] max-w-[320px] shrink-0 snap-center sm:w-auto sm:max-w-none rounded-2xl overflow-hidden bg-[var(--bg-surface)] border border-[var(--border-subtle)] hover:border-[var(--border-strong)] hover:-translate-y-0.5 transition flex flex-col shadow-sm"
                          >
                            <div
                              style={{ background: ev.posterGradient }}
                              className="group relative h-36 sm:h-40 overflow-hidden text-white flex flex-col justify-between p-4"
                            >
                              {ev.imageUrl && (
                                <img
                                  src={ev.imageUrl}
                                  alt={ev.title}
                                  loading="lazy"
                                  className="absolute inset-0 w-full h-full object-cover group-hover:scale-105 transition-transform duration-500"
                                />
                              )}
                              <div className="absolute inset-0 bg-gradient-to-t from-black/85 via-black/35 to-black/25" />
                              <div className="relative z-10 flex items-center justify-between gap-2">
                                <span className="px-2.5 py-0.5 rounded-full text-[11px] font-bold bg-black/55 backdrop-blur-sm">
                                  {ev.category}
                                </span>
                                <div className="flex items-center gap-1.5">
                                  {ev.showtimesCount > 1 && (
                                    <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-black/55 backdrop-blur-sm">
                                      {ev.showtimesCount} Shows
                                    </span>
                                  )}
                                  <span className="px-2.5 py-0.5 rounded-full text-[11px] font-bold bg-white/20 backdrop-blur-sm">
                                    {ev.badgeLabel}
                                  </span>
                                </div>
                              </div>
                              <h3 className="relative z-10 text-base font-extrabold leading-snug drop-shadow">{ev.title}</h3>
                            </div>

                            <div className="p-4 flex flex-col gap-2.5 flex-1">
                              <div className="text-xs text-[var(--text-secondary)] space-y-1">
                                <div className="flex items-center gap-1.5">
                                  <Calendar size={13} className="text-[var(--accent-bright)] shrink-0" />
                                  {new Date(ev.startsAt).toLocaleDateString('en-IN', {
                                    weekday: 'short',
                                    day: 'numeric',
                                    month: 'short',
                                    hour: '2-digit',
                                    minute: '2-digit'
                                  })}
                                </div>
                                <div className="flex items-center gap-1.5">
                                  <MapPin size={13} className="text-[var(--accent-bright)] shrink-0" />
                                  <span className="truncate">{ev.venue} · {ev.city}</span>
                                </div>
                              </div>

                              <div className="h-1 rounded-full bg-[var(--bg-elevated)] overflow-hidden">
                                <div style={{ width: `${pctLeft}%` }} className={`h-full transition-all ${barCls}`} />
                              </div>

                              <div className="mt-auto pt-2.5 border-t border-[var(--border-subtle)] flex items-center justify-between gap-2">
                                <div>
                                  <div className="flex items-center gap-1 text-[11px] text-[var(--text-muted)]">
                                    <span>From</span>
                                    {maxSurge > 0 && (
                                      <span className="inline-flex items-center gap-0.5 text-[var(--warning)] font-bold">
                                        <TrendingUp size={11} /> High Demand
                                      </span>
                                    )}
                                  </div>
                                  <div className="text-lg font-extrabold leading-tight">{formatINR(ev.lowestPrice)}</div>
                                  <div className={`text-[11px] ${ev.totalRemaining <= 15 ? 'text-[var(--warning)] font-semibold' : 'text-[var(--text-muted)]'}`}>
                                    {soldOut ? 'Sold Out' : `${ev.totalRemaining} seats left`}
                                  </div>
                                </div>

                                <button
                                  disabled={soldOut}
                                  onClick={() => setSeatModalEventId(ev.eventId)}
                                  className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl text-xs font-semibold bg-gradient-to-r from-rose-500 to-orange-500 text-white hover:opacity-95 disabled:opacity-45 transition cursor-pointer shadow-sm"
                                >
                                  <Ticket size={14} /> {soldOut ? 'Sold Out' : 'Book Tickets'}
                                </button>
                              </div>
                            </div>
                          </article>
                        );
                      })}
                    </section>
                  </div>
                )}
              </>
            )}

            {activeTab === 'passes' && (
              <div className="space-y-6">
                <div>
                  <h2 className="text-xl font-extrabold">My Passes &amp; Holds — {activeBuyer.name}</h2>
                  <p className="text-xs text-[var(--text-secondary)]">
                    Seats held for 5 minutes while you finish checkout and your confirmed digital entry passes.
                  </p>
                </div>

                <div className="space-y-3">
                  <h3 className="text-xs font-bold tracking-wider uppercase text-[var(--text-secondary)]">
                    Active Seat Holds ({pendingHolds.length})
                  </h3>
                  {pendingHolds.length === 0 ? (
                    <div className="rounded-2xl p-6 text-center text-xs text-[var(--text-muted)] bg-[var(--bg-surface)] border border-[var(--border-subtle)]">
                      No active holds right now. Open any event in Discover to choose your seats.
                    </div>
                  ) : (
                    <div className="flex overflow-x-auto snap-x snap-mandatory gap-4 pb-2 -mx-3 px-3 sm:mx-0 sm:px-0 sm:grid sm:grid-cols-2 sm:overflow-visible no-scrollbar">
                      {pendingHolds.map((res) => (
                        <HoldCard
                          key={res.reservationId}
                          res={res}
                          onCheckout={(id) => checkoutMutation.mutate(id)}
                          loading={checkoutMutation.isPending}
                        />
                      ))}
                    </div>
                  )}
                </div>

                <div className="space-y-3">
                  <h3 className="flex items-center gap-1.5 text-xs font-bold tracking-wider uppercase text-[var(--text-secondary)]">
                    <ShieldCheck size={15} className="text-[var(--success)]" /> Confirmed Digital Passes ({orders.length})
                  </h3>
                  {orders.length === 0 ? (
                    <div className="rounded-2xl p-6 text-center text-xs text-[var(--text-muted)] bg-[var(--bg-surface)] border border-[var(--border-subtle)]">
                      No confirmed passes yet for {activeBuyer.name}.
                    </div>
                  ) : (
                    <div className="flex overflow-x-auto snap-x snap-mandatory gap-4 pb-2 -mx-3 px-3 sm:mx-0 sm:px-0 sm:grid sm:grid-cols-2 sm:overflow-visible no-scrollbar">
                      {orders.map((ord) => (
                        <div
                          key={ord.id}
                          className="w-[85vw] max-w-[340px] shrink-0 snap-center sm:w-auto sm:max-w-none ticket-perforated rounded-2xl bg-[var(--bg-surface)] border border-[var(--border-subtle)] border-l-4 border-l-sky-500 p-5 flex items-center justify-between gap-4 shadow-sm"
                        >
                          <div className="space-y-1.5 min-w-0">
                            <div className="flex items-center gap-2 flex-wrap">
                              <span className="font-extrabold text-sm truncate">{ord.event_title}</span>
                              <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-[var(--success-soft)] text-[var(--success)]">
                                CONFIRMED
                              </span>
                            </div>
                            <div className="text-xs text-[var(--text-secondary)] truncate">
                              {ord.venue} · {ord.city}{ord.showtime_label ? ` · ${ord.showtime_label}` : ''}
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5 pt-1 text-xs">
                              <span className="px-2 py-0.5 rounded-md bg-[var(--bg-elevated)] font-semibold">{ord.ticket_type}</span>
                              <span className="px-2 py-0.5 rounded-md bg-[var(--accent-soft)] text-[var(--accent-bright)] font-mono font-bold">
                                {ord.seat_labels || `${ord.quantity}x`}
                              </span>
                              <span className="font-extrabold">{formatINR(ord.amount)}</span>
                            </div>
                            <div className="font-mono text-[10.5px] text-[var(--text-muted)] pt-1 flex items-center gap-2">
                              <span>{ord.id} · {new Date(ord.created_at).toLocaleTimeString()}</span>
                              <button
                                type="button"
                                onClick={() => {
                                  navigator.clipboard?.writeText(ord.id);
                                  showToast(`Copied pass ID ${ord.id}`, 'info');
                                }}
                                title="Copy Order ID"
                                className="hover:text-[var(--accent-bright)] cursor-pointer"
                              >
                                <Copy size={12} />
                              </button>
                            </div>
                          </div>

                          <div className="pl-3 border-l border-dashed border-[var(--border-strong)] shrink-0 flex flex-col items-center gap-1">
                            <QrStub seed={ord.id} />
                            <span className="font-mono text-[9px] text-[var(--text-muted)]">ENTRY QR</span>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )}

            {activeTab === 'telemetry' && (
              <TelemetryView apiBase={API_BASE} showToast={showToast} />
            )}

            {activeTab === 'admin' && (
              <AdminView apiBase={API_BASE} catalog={catalog} onRefresh={invalidateAll} showToast={showToast} />
            )}
          </>
        )}
      </main>

      {seatModalEventId && apiOnline && (
        <SeatMapModal
          apiBase={API_BASE}
          eventId={seatModalEventId}
          selectedUser={selectedUser}
          onClose={() => setSeatModalEventId(null)}
          onBooked={(nextTab) => {
            invalidateAll();
            if (nextTab) setActiveTab(nextTab);
          }}
          showToast={showToast}
        />
      )}
    </div>
  );
}

function QrStub({ seed }) {
  const cells = [];
  let hash = 0;
  for (let i = 0; i < seed.length; i++) {
    hash = (hash * 31 + seed.charCodeAt(i)) >>> 0;
  }
  for (let r = 0; r < 7; r++) {
    for (let c = 0; c < 7; c++) {
      const corner = (r < 2 && c < 2) || (r < 2 && c > 4) || (r > 4 && c < 2);
      const on = corner || (((hash >> ((r * 7 + c) % 24)) ^ (r + c)) & 1) === 1;
      if (on) {
        cells.push(<rect key={`${r}_${c}`} x={c * 8 + 2} y={r * 8 + 2} width="6.5" height="6.5" rx="1.2" fill="currentColor" />);
      }
    }
  }
  return (
    <svg width="58" height="58" viewBox="0 0 60 60" className="text-[var(--text-primary)] bg-[var(--bg-elevated)] p-1 rounded-lg border border-[var(--border-subtle)]">
      {cells}
    </svg>
  );
}

function HoldCard({ res, onCheckout, loading }) {
  const [timeLeft, setTimeLeft] = useState(0);

  useEffect(() => {
    const exp = new Date(res.expiresAt).getTime();
    const tick = () => setTimeLeft(Math.max(0, Math.floor((exp - Date.now()) / 1000)));
    tick();
    const id = setInterval(tick, 1000);
    return () => clearInterval(id);
  }, [res.expiresAt]);

  const mins = String(Math.floor(timeLeft / 60)).padStart(2, '0');
  const secs = String(timeLeft % 60).padStart(2, '0');
  const expired = timeLeft <= 0;
  const pctLeft = Math.min(100, Math.round((timeLeft / 300) * 100));

  return (
    <div
      className={`w-[85vw] max-w-[340px] shrink-0 snap-center sm:w-auto sm:max-w-none rounded-2xl p-4 bg-[var(--bg-surface)] border border-[var(--border-subtle)] border-l-4 ${
        expired ? 'border-l-rose-500' : 'border-l-amber-500'
      } flex flex-col gap-3 shadow-sm`}
    >
      <div className="flex items-center justify-between gap-2">
        <strong className="text-sm font-bold truncate">{res.eventTitle}</strong>
        <span
          className={`inline-flex items-center gap-1 px-2.5 py-0.5 rounded-full font-mono text-[11px] font-bold ${
            expired ? 'bg-[var(--danger-soft)] text-[var(--danger)]' : 'bg-[var(--warning-soft)] text-[var(--warning)]'
          }`}
        >
          <Clock size={11} /> {expired ? 'EXPIRED' : `${mins}:${secs}`}
        </span>
      </div>
      <div className="h-1 rounded-full bg-[var(--bg-elevated)] overflow-hidden">
        <div
          style={{ width: `${pctLeft}%` }}
          className={`h-full transition-all duration-1000 ${expired ? 'bg-rose-500' : 'bg-amber-500'}`}
        />
      </div>
      <div className="text-xs text-[var(--text-secondary)]">
        {res.showtimeLabel ? <>{res.showtimeLabel} · </> : null}
        Tier: <b className="text-[var(--text-primary)]">{res.ticketType}</b> · Seats:{' '}
        <b className="font-mono text-[var(--text-primary)]">{res.seatLabels || `${res.quantity}x`}</b> · Total:{' '}
        <b className="text-[var(--text-primary)]">{formatINR(res.totalPrice)}</b>
      </div>
      <button
        disabled={expired || loading}
        onClick={() => onCheckout(res.reservationId)}
        className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl text-xs font-semibold bg-gradient-to-r from-rose-500 to-orange-500 text-white hover:opacity-95 disabled:opacity-45 transition cursor-pointer"
      >
        <CreditCard size={14} /> Pay &amp; Confirm ({formatINR(res.totalPrice)})
      </button>
    </div>
  );
}
