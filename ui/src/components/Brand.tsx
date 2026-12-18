export default function Brand({ compact = false }: { compact?: boolean }) {
  return (
    <div className="inline-flex items-center gap-2.5 select-none">
      <svg
        xmlns="http://www.w3.org/2000/svg"
        viewBox="0 0 32 32"
        width="28"
        height="28"
        aria-hidden="true"
        className="shrink-0"
      >
        <rect x="2" y="2" width="28" height="28" rx="8" fill="var(--pc-accent)" />
        <circle cx="10" cy="10" r="3" fill="var(--pc-accent-text)" />
        <circle cx="22" cy="10" r="3" fill="var(--pc-accent-text)" opacity="0.72" />
        <circle cx="22" cy="22" r="3" fill="var(--pc-accent-text)" />
        <path
          d="M13 10h6M10 13v5a4 4 0 0 0 4 4h5"
          stroke="var(--pc-accent-text)"
          strokeWidth="2.2"
          fill="none"
          strokeLinecap="round"
        />
      </svg>
      {!compact && (
        <div className="leading-tight">
          <div className="text-sm font-semibold tracking-tight text-[var(--pc-text)]">
            PocketContext
          </div>
          <div className="text-[11px] font-semibold uppercase tracking-[0.16em] text-[var(--pc-accent)]">
            Flow
          </div>
        </div>
      )}
    </div>
  );
}
