import { useEffect, useMemo, useState } from "react";
import {
  ArrowRight,
  Check,
  ChevronLeft,
  ChevronRight,
  Inbox,
  Search,
  UserCheck,
  X,
} from "lucide-react";
import Help from "./Help";
import { Button } from "./ui/primitives";
import type { ApprovalRecord } from "../types";

interface Props {
  approvals: ApprovalRecord[];
  initialSelectedId?: string | null;
  onDecide: (id: string, approved: boolean, comment: string) => Promise<void>;
  onBulkDecide: (
    ids: string[],
    approved: boolean,
    comment: string,
  ) => Promise<void>;
  onInspectRun: (runId: string) => void;
}

const PAGE_SIZE = 50;

function fmtTime(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString();
}

function summarizeObject(summary: unknown): string {
  if (!summary || typeof summary !== "object" || Array.isArray(summary)) {
    return "";
  }
  const obj = summary as Record<string, unknown>;
  const parts: string[] = [];
  for (const key of ["email", "company", "seat_count", "score"]) {
    const val = obj[key];
    if (val !== undefined && val !== null && val !== "") {
      if (key === "score") parts.push(`score ${val}`);
      else if (key === "seat_count") parts.push(`${val} seats`);
      else parts.push(String(val));
    }
  }
  if (parts.length > 0) return parts.join(" · ");
  const entries = Object.entries(obj)
    .filter(([, v]) => typeof v === "string" || typeof v === "number")
    .slice(0, 3);
  return entries.map(([k, v]) => `${k}: ${String(v).slice(0, 32)}`).join(" · ");
}

function humanKey(key: string): string {
  return key
    .replace(/[_-]+/g, " ")
    .replace(/\b\w/g, (ch) => ch.toUpperCase());
}

export function ApprovalQueue({
  approvals,
  initialSelectedId,
  onDecide,
  onBulkDecide,
  onInspectRun,
}: Props) {
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(
    initialSelectedId ?? approvals[0]?.id ?? null,
  );
  const [checkedIds, setCheckedIds] = useState<Set<string>>(() => new Set());
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (initialSelectedId && approvals.some((a) => a.id === initialSelectedId)) {
      setSelectedId(initialSelectedId);
    }
  }, [initialSelectedId, approvals]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return approvals;
    return approvals.filter((ap) => {
      if (
        ap.title.toLowerCase().includes(q) ||
        ap.run_id.toLowerCase().includes(q) ||
        ap.step_id.toLowerCase().includes(q) ||
        (ap.description || "").toLowerCase().includes(q)
      ) {
        return true;
      }
      if (ap.summary !== undefined && ap.summary !== null) {
        return JSON.stringify(ap.summary).toLowerCase().includes(q);
      }
      return false;
    });
  }, [approvals, query]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const safePage = Math.min(page, totalPages - 1);
  const pageItems = filtered.slice(
    safePage * PAGE_SIZE,
    (safePage + 1) * PAGE_SIZE,
  );

  // Keep selectedId pointing to a valid item; auto-advance if decided.
  useEffect(() => {
    if (filtered.length === 0) {
      setSelectedId(null);
      return;
    }
    if (!selectedId || !filtered.some((a) => a.id === selectedId)) {
      setSelectedId(filtered[0].id);
    }
  }, [filtered, selectedId]);

  // Prune checked IDs that are no longer pending.
  useEffect(() => {
    const valid = new Set(approvals.map((a) => a.id));
    setCheckedIds((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (valid.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [approvals]);

  const activeIdx = filtered.findIndex((a) => a.id === selectedId);
  const active = activeIdx >= 0 ? filtered[activeIdx] : null;

  const allOnPageChecked =
    pageItems.length > 0 && pageItems.every((a) => checkedIds.has(a.id));

  const toggleCheck = (id: string) => {
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleAllOnPage = () => {
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (allOnPageChecked) {
        for (const item of pageItems) next.delete(item.id);
      } else {
        for (const item of pageItems) next.add(item.id);
      }
      return next;
    });
  };

  const decideSingle = async (ap: ApprovalRecord, approved: boolean) => {
    setBusy(true);
    try {
      const nextCandidate =
        filtered[activeIdx + 1]?.id ?? filtered[activeIdx - 1]?.id ?? null;
      await onDecide(ap.id, approved, comment);
      setComment("");
      setSelectedId(nextCandidate);
    } finally {
      setBusy(false);
    }
  };

  const decideSelectedBulk = async (approved: boolean) => {
    const ids = Array.from(checkedIds);
    if (ids.length === 0) return;
    setBusy(true);
    try {
      await onBulkDecide(ids, approved, comment);
      setComment("");
      setCheckedIds(new Set());
    } finally {
      setBusy(false);
    }
  };

  if (approvals.length === 0) {
    return (
      <section className="pc-card p-8 text-center space-y-2">
        <div className="inline-flex h-10 w-10 items-center justify-center rounded-full bg-[var(--pc-accent-soft)] text-[var(--pc-accent)] mx-auto">
          <Inbox size={20} />
        </div>
        <h2 className="text-base font-semibold m-0">All caught up</h2>
        <p className="text-sm text-[var(--pc-text-muted)] m-0">
          No pending approvals in the backlog right now.
        </p>
      </section>
    );
  }

  const summaryObj =
    active?.summary &&
    typeof active.summary === "object" &&
    !Array.isArray(active.summary)
      ? (active.summary as Record<string, unknown>)
      : null;

  const shortFields = summaryObj
    ? Object.entries(summaryObj).filter(
        ([, v]) =>
          typeof v !== "object" && String(v ?? "").length <= 64,
      )
    : [];
  const longFields = summaryObj
    ? Object.entries(summaryObj).filter(
        ([, v]) =>
          typeof v === "object" || String(v ?? "").length > 64,
      )
    : [];

  return (
    <div className="grid grid-cols-1 lg:grid-cols-[320px_1fr] gap-5 items-start">
      {/* Left: Dense searchable & paginated backlog queue */}
      <section className="pc-card flex flex-col overflow-hidden">
        <div className="p-3.5 border-b border-[var(--pc-border)] flex flex-col gap-2.5">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-sm font-semibold m-0 inline-flex items-center">
              Pending ({filtered.length}
              {filtered.length !== approvals.length
                ? ` of ${approvals.length}`
                : ""}
              )
              <Help topic="approvals" />
            </h2>
            <label className="inline-flex items-center gap-1.5 text-xs text-[var(--pc-text-muted)] cursor-pointer select-none">
              <input
                type="checkbox"
                checked={allOnPageChecked}
                onChange={toggleAllOnPage}
                className="w-3.5 h-3.5 accent-[var(--pc-accent)] cursor-pointer"
              />
              Select page
            </label>
          </div>

          <div className="relative">
            <Search
              size={14}
              className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--pc-text-muted)] pointer-events-none"
            />
            <input
              type="search"
              className="pc-input !pl-8 !py-1.5 !text-xs"
              placeholder="Filter by company, email, run ID…"
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setPage(0);
              }}
            />
          </div>

          {checkedIds.size > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[var(--pc-surface-subtle)] border border-[var(--pc-border)] px-2.5 py-2">
              <span className="text-xs font-semibold">
                {checkedIds.size} selected
              </span>
              <div className="flex items-center gap-1.5">
                <Button
                  variant="primary"
                  size="sm"
                  disabled={busy}
                  onClick={() => void decideSelectedBulk(true)}
                >
                  <Check size={13} /> Approve ({checkedIds.size})
                </Button>
                <Button
                  variant="danger"
                  size="sm"
                  disabled={busy}
                  onClick={() => void decideSelectedBulk(false)}
                >
                  <X size={13} /> Reject
                </Button>
              </div>
            </div>
          )}
        </div>

        <div className="divide-y divide-[var(--pc-border)] max-h-[calc(100dvh-280px)] overflow-y-auto">
          {pageItems.length === 0 ? (
            <p className="p-4 text-xs text-[var(--pc-text-muted)] m-0">
              No pending approvals match “{query}”.
            </p>
          ) : (
            pageItems.map((ap) => {
              const isSelected = active?.id === ap.id;
              const isChecked = checkedIds.has(ap.id);
              const preview = summarizeObject(ap.summary);
              return (
                <div
                  key={ap.id}
                  className={`flex items-start gap-2.5 px-3.5 py-2.5 transition ${
                    isSelected
                      ? "bg-[var(--pc-accent-soft)]/60"
                      : "hover:bg-[var(--pc-surface-subtle)]"
                  }`}
                >
                  <input
                    type="checkbox"
                    aria-label={`Select ${ap.title}`}
                    checked={isChecked}
                    onChange={() => toggleCheck(ap.id)}
                    className="mt-1 w-3.5 h-3.5 shrink-0 accent-[var(--pc-accent)] cursor-pointer"
                  />
                  <button
                    type="button"
                    onClick={() => setSelectedId(ap.id)}
                    className="flex-1 min-w-0 text-left bg-transparent border-0 p-0 cursor-pointer space-y-0.5"
                  >
                    <div className="text-xs font-semibold text-[var(--pc-text)] truncate">
                      {ap.title}
                    </div>
                    {preview && (
                      <div className="text-[11px] text-[var(--pc-text-muted)] truncate">
                        {preview}
                      </div>
                    )}
                    <div className="text-[10px] text-[var(--pc-text-muted)] flex items-center justify-between gap-2">
                      <code className="truncate">{ap.run_id}</code>
                      <span className="shrink-0">{fmtTime(ap.created_at)}</span>
                    </div>
                  </button>
                </div>
              );
            })
          )}
        </div>

        {totalPages > 1 && (
          <div className="flex items-center justify-between gap-2 px-3.5 py-2.5 border-t border-[var(--pc-border)] text-xs text-[var(--pc-text-muted)]">
            <span>
              {safePage * PAGE_SIZE + 1}–
              {Math.min((safePage + 1) * PAGE_SIZE, filtered.length)} of{" "}
              {filtered.length}
            </span>
            <div className="flex items-center gap-1">
              <Button
                variant="secondary"
                size="sm"
                disabled={safePage === 0}
                onClick={() => setPage((p) => Math.max(0, p - 1))}
              >
                <ChevronLeft size={13} />
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={safePage >= totalPages - 1}
                onClick={() => setPage((p) => Math.min(totalPages - 1, p + 1))}
              >
                <ChevronRight size={13} />
              </Button>
            </div>
          </div>
        )}
      </section>

      {/* Right: Focused single-item review pane with auto-advance */}
      <section className="pc-card p-5 flex flex-col gap-4">
        {!active ? (
          <p className="text-sm text-[var(--pc-text-muted)]">
            Select an item from the queue to review and decide.
          </p>
        ) : (
          <>
            {/* Top toolbar: status + counter on left, prev/next + view run on right */}
            <div className="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-[var(--pc-border)]">
              <div className="flex items-center gap-2">
                <span className="pc-chip pc-chip--review">
                  <UserCheck size={12} /> Manual review
                </span>
                <Help topic="manual-review" />
                <span className="text-xs text-[var(--pc-text-muted)]">
                  Item {activeIdx + 1} of {filtered.length}
                </span>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <Button
                  variant="secondary"
                  size="icon"
                  aria-label="Previous approval"
                  disabled={activeIdx <= 0}
                  onClick={() =>
                    activeIdx > 0 && setSelectedId(filtered[activeIdx - 1].id)
                  }
                >
                  <ChevronLeft size={14} />
                </Button>
                <Button
                  variant="secondary"
                  size="icon"
                  aria-label="Next approval"
                  disabled={activeIdx < 0 || activeIdx >= filtered.length - 1}
                  onClick={() =>
                    activeIdx < filtered.length - 1 &&
                    setSelectedId(filtered[activeIdx + 1].id)
                  }
                >
                  <ChevronRight size={14} />
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => onInspectRun(active.run_id)}
                >
                  View Run <ArrowRight size={13} />
                </Button>
              </div>
            </div>

            {/* Title & run metadata */}
            <div className="flex flex-col gap-1">
              <h2 className="text-lg font-semibold leading-snug">
                {active.title}
              </h2>
              <p className="text-xs text-[var(--pc-text-muted)]">
                Run <code>{active.run_id}</code> · Step{" "}
                <code>{active.step_id}</code> · {fmtTime(active.created_at)}
              </p>
              {active.description && (
                <p className="text-sm text-[var(--pc-text-muted)] mt-1">
                  {active.description}
                </p>
              )}
            </div>

            {summaryObj ? (
              <div className="flex flex-col gap-3">
                {shortFields.length > 0 && (
                  <dl className="grid grid-cols-2 gap-2.5">
                    {shortFields.map(([k, v]) => (
                      <div
                        key={k}
                        className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] px-3 py-2.5"
                      >
                        <dt className="text-[11px] font-medium text-[var(--pc-text-muted)]">
                          {humanKey(k)}
                        </dt>
                        <dd className="text-sm font-medium text-[var(--pc-text)] mt-0.5 break-words">
                          {String(v ?? "—")}
                        </dd>
                      </div>
                    ))}
                  </dl>
                )}
                {longFields.map(([k, v]) => (
                  <div
                    key={k}
                    className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] p-3 flex flex-col gap-1.5"
                  >
                    <div className="text-[11px] font-medium text-[var(--pc-text-muted)]">
                      {humanKey(k)}
                    </div>
                    {typeof v === "string" ? (
                      <p className="text-sm text-[var(--pc-text)] leading-relaxed whitespace-pre-wrap">
                        {v}
                      </p>
                    ) : (
                      <pre className="pc-code">
                        {JSON.stringify(v, null, 2)}
                      </pre>
                    )}
                  </div>
                ))}
                <details>
                  <summary className="cursor-pointer text-xs text-[var(--pc-text-muted)] select-none">
                    View raw JSON
                  </summary>
                  <pre className="pc-code mt-2">
                    {JSON.stringify(active.summary, null, 2)}
                  </pre>
                </details>
              </div>
            ) : (
              active.summary !== undefined &&
              active.summary !== null && (
                <pre className="pc-code">
                  {JSON.stringify(active.summary, null, 2)}
                </pre>
              )
            )}

            {/* Clean two-row decision footer so note and buttons never collide or wrap awkwardly */}
            <div className="pt-3.5 border-t border-[var(--pc-border)] flex flex-col gap-3">
              <input
                className="pc-input"
                placeholder="Optional note (e.g. Looks good!)"
                value={comment}
                onChange={(e) => setComment(e.target.value)}
              />
              <div className="flex flex-wrap items-center gap-2.5">
                <Button
                  variant="primary"
                  disabled={busy}
                  onClick={() => void decideSingle(active, true)}
                >
                  <Check size={14} /> {active.approve_text || "Approve"}
                </Button>
                <Button
                  variant="danger"
                  disabled={busy}
                  onClick={() => void decideSingle(active, false)}
                >
                  <X size={14} /> {active.reject_text || "Reject"}
                </Button>
              </div>
            </div>
          </>
        )}
      </section>
    </div>
  );
}
