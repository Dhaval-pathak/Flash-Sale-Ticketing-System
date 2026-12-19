import React from 'react';
import {
  Compass,
  Ticket,
  Activity,
  SlidersHorizontal,
  Sun,
  Moon,
  Monitor,
  User
} from 'lucide-react';

export default function Navbar({
  activeTab,
  setActiveTab,
  users,
  selectedUser,
  onSelectUser,
  themeMode,
  onChangeTheme,
  apiOnline,
  passesCount
}) {
  const navItems = [
    { id: 'discover', label: 'Discover', icon: Compass },
    { id: 'passes', label: `My Passes${passesCount > 0 ? ` (${passesCount})` : ''}`, icon: Ticket },
    { id: 'telemetry', label: 'Telemetry', icon: Activity },
    { id: 'admin', label: 'Admin', icon: SlidersHorizontal }
  ];

  const themeOptions = [
    { id: 'system', icon: Monitor, title: 'System Theme' },
    { id: 'light', icon: Sun, title: 'Light Mode' },
    { id: 'dark', icon: Moon, title: 'Dark Mode' }
  ];

  return (
    <header className="sticky top-0 z-40 border-b border-[var(--border-subtle)] bg-[var(--bg-nav)] backdrop-blur-md">
      <div className="max-w-5xl mx-auto px-3 sm:px-6 py-2.5 sm:py-3 flex flex-wrap items-center justify-between gap-2.5 sm:gap-3">
        {/* Brand Logo */}
        <button
          type="button"
          onClick={() => setActiveTab('discover')}
          className="flex items-center gap-2.5 text-left cursor-pointer group"
        >
          <svg
            width="34"
            height="34"
            viewBox="0 0 36 36"
            fill="none"
            aria-label="StageDrop Logo"
            className="transition-transform group-hover:scale-105"
          >
            <defs>
              <linearGradient id="sdGrad" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
                <stop offset="0%" stopColor="#f43f5e" />
                <stop offset="100%" stopColor="#f97316" />
              </linearGradient>
            </defs>
            <rect width="36" height="36" rx="10" fill="url(#sdGrad)" />
            <path
              d="M19.5 8L11.5 19.5H17.5L16 28L24.5 16H18.5L19.5 8Z"
              fill="#ffffff"
              stroke="#ffffff"
              strokeWidth="1"
              strokeLinejoin="round"
            />
          </svg>
          <div>
            <div className="font-extrabold text-base tracking-tight leading-none">StageDrop</div>
            <div className="mt-1 flex items-center gap-1.5 text-[11px] text-[var(--text-muted)] font-medium">
              <span
                className={`w-1.5 h-1.5 rounded-full ${
                  apiOnline ? 'bg-sky-400 animate-pulse' : 'bg-rose-500'
                }`}
              />
              {apiOnline ? 'Tickets Live' : 'Be Right Back'}
            </div>
          </div>
        </button>

        {/* Navigation Links */}
        <nav className="order-3 sm:order-2 w-full sm:w-auto flex items-center gap-1.5 overflow-x-auto no-scrollbar pb-0.5 sm:pb-0">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = activeTab === item.id;
            return (
              <button
                key={item.id}
                onClick={() => setActiveTab(item.id)}
                className={`inline-flex items-center gap-1.5 px-2.5 sm:px-3 py-1.5 rounded-xl text-xs font-semibold border transition shrink-0 cursor-pointer ${
                  active
                    ? 'bg-[var(--accent-soft)] text-[var(--accent-bright)] border-rose-500/35'
                    : 'bg-transparent text-[var(--text-secondary)] border-transparent hover:bg-[var(--bg-elevated)]'
                }`}
              >
                <Icon size={14} />
                {item.label}
              </button>
            );
          })}
        </nav>

        {/* Right Controls: Theme Toggle + Top-Right User Switcher Dropdown */}
        <div className="order-2 sm:order-3 flex items-center gap-2">
          <div className="flex items-center gap-0.5 p-1 rounded-xl bg-[var(--bg-elevated)] border border-[var(--border-subtle)]">
            {themeOptions.map((opt) => {
              const Icon = opt.icon;
              const active = themeMode === opt.id;
              return (
                <button
                  key={opt.id}
                  onClick={() => onChangeTheme(opt.id)}
                  title={opt.title}
                  className={`p-1.5 rounded-lg transition cursor-pointer ${
                    active
                      ? 'bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-sm'
                      : 'text-[var(--text-muted)] hover:text-[var(--text-primary)]'
                  }`}
                >
                  <Icon size={13} />
                </button>
              );
            })}
          </div>

          <div className="relative flex items-center">
            <User size={14} className="absolute left-2.5 text-[var(--accent-bright)] pointer-events-none" />
            <select
              aria-label="Switch Active User"
              value={selectedUser}
              onChange={(e) => onSelectUser(e.target.value)}
              className="pl-8 pr-3 py-1.5 rounded-xl text-xs font-semibold bg-[var(--bg-elevated)] text-[var(--text-primary)] border border-[var(--border-subtle)] focus:border-[var(--accent)] outline-none cursor-pointer"
            >
              {users.map((u) => (
                <option key={u.id} value={u.id}>
                  {u.name}
                </option>
              ))}
            </select>
          </div>
        </div>
      </div>
    </header>
  );
}
