import type { StepRunRecord, WorkflowDef } from "../types";

interface Props {
  workflow: WorkflowDef;
  stepRuns: StepRunRecord[];
  selectedStepId: string | null;
  onSelectStep: (id: string) => void;
}

const NODE_W = 212;
const NODE_H = 68;
const GAP_X = 128;
const GAP_Y = 32;
const PAD = 24;

function statusColors(status?: string): {
  fill: string;
  stroke: string;
  badge: string;
  label: string;
} {
  switch (status) {
    case "completed":
      return {
        fill: "var(--pc-accent-soft)",
        stroke: "var(--pc-accent)",
        badge: "var(--pc-accent)",
        label: "Done",
      };
    case "running":
      return {
        fill: "var(--pc-info-soft)",
        stroke: "var(--pc-info)",
        badge: "var(--pc-info)",
        label: "Running",
      };
    case "waiting_approval":
      return {
        fill: "var(--pc-review-soft)",
        stroke: "var(--pc-review)",
        badge: "var(--pc-review)",
        label: "Review",
      };
    case "waiting_timer":
      return {
        fill: "var(--pc-purple-soft)",
        stroke: "var(--pc-purple)",
        badge: "var(--pc-purple)",
        label: "Waiting",
      };
    case "failed":
    case "needs_attention":
      return {
        fill: "var(--pc-danger-soft)",
        stroke: "var(--pc-danger)",
        badge: "var(--pc-danger)",
        label: status === "failed" ? "Failed" : "Attention",
      };
    default:
      return {
        fill: "var(--pc-surface)",
        stroke: "var(--pc-border-strong)",
        badge: "var(--pc-text-muted)",
        label: "Idle",
      };
  }
}

export function FlowGraph({
  workflow,
  stepRuns,
  selectedStepId,
  onSelectStep,
}: Props) {
  const rank = new Map<string, number>();
  rank.set(workflow.entry_step_id, 0);
  let changed = true;
  for (let iter = 0; iter < workflow.steps.length + 2 && changed; iter++) {
    changed = false;
    for (const e of workflow.edges) {
      const rFrom = rank.get(e.from) ?? 0;
      const rTo = rank.get(e.to);
      if (rTo === undefined || rTo < rFrom + 1) {
        rank.set(e.to, rFrom + 1);
        changed = true;
      }
    }
  }
  const columns = new Map<number, string[]>();
  for (const s of workflow.steps) {
    const col = rank.get(s.id) ?? 0;
    const list = columns.get(col) ?? [];
    list.push(s.id);
    columns.set(col, list);
  }

  const maxCol = Math.max(0, ...Array.from(columns.keys()));
  const maxRows = Math.max(
    1,
    ...Array.from(columns.values()).map((c) => c.length),
  );

  const pos = new Map<string, { x: number; y: number }>();
  for (let c = 0; c <= maxCol; c++) {
    const ids = columns.get(c) ?? [];
    const colHeight = ids.length * NODE_H + (ids.length - 1) * GAP_Y;
    const totalHeight = maxRows * NODE_H + (maxRows - 1) * GAP_Y;
    const offsetY = PAD + (totalHeight - colHeight) / 2;
    ids.forEach((id, rowIdx) => {
      pos.set(id, {
        x: PAD + c * (NODE_W + GAP_X),
        y: offsetY + rowIdx * (NODE_H + GAP_Y),
      });
    });
  }

  const width = PAD * 2 + (maxCol + 1) * NODE_W + maxCol * GAP_X;
  const height = PAD * 2 + maxRows * NODE_H + (maxRows - 1) * GAP_Y;

  const byStep = new Map<string, StepRunRecord>();
  for (const sr of stepRuns) {
    byStep.set(sr.step_id, sr);
  }

  return (
    <div className="overflow-x-auto rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] p-2">
      <svg
        width={width}
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        className="block mx-auto"
      >
        <defs>
          <marker
            id="flow-arrow"
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="6"
            markerHeight="6"
            orient="auto-start-reverse"
          >
            <path d="M 0 1 L 10 5 L 0 9 z" fill="var(--pc-text-muted)" />
          </marker>
          <marker
            id="flow-arrow-active"
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="6"
            markerHeight="6"
            orient="auto-start-reverse"
          >
            <path d="M 0 1 L 10 5 L 0 9 z" fill="var(--pc-accent)" />
          </marker>
        </defs>

        {workflow.edges.map((e, i) => {
          const from = pos.get(e.from);
          const to = pos.get(e.to);
          if (!from || !to) return null;
          const x1 = from.x + NODE_W;
          const y1 = from.y + NODE_H / 2;
          const x2 = to.x;
          const y2 = to.y + NODE_H / 2;
          const cx = (x1 + x2) / 2;
          const active =
            byStep.get(e.from)?.status === "completed" && byStep.has(e.to);
          const labelX = cx;
          const labelY = (y1 + y2) / 2;
          const pillW = e.label ? Math.max(54, e.label.length * 6.8 + 16) : 0;
          const pillH = 20;
          return (
            <g key={`${e.from}-${e.to}-${i}`}>
              <path
                d={`M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}`}
                fill="none"
                stroke={active ? "var(--pc-accent)" : "var(--pc-border-strong)"}
                strokeWidth={active ? 2.25 : 1.75}
                markerEnd={
                  active ? "url(#flow-arrow-active)" : "url(#flow-arrow)"
                }
              />
              {e.label && (
                <g transform={`translate(${labelX}, ${labelY})`}>
                  <rect
                    x={-pillW / 2}
                    y={-pillH / 2}
                    width={pillW}
                    height={pillH}
                    rx="10"
                    fill="var(--pc-surface)"
                    stroke={
                      active ? "var(--pc-accent)" : "var(--pc-border-strong)"
                    }
                    strokeWidth="1"
                  />
                  <text
                    x="0"
                    y="0"
                    textAnchor="middle"
                    dominantBaseline="central"
                    fontSize="11"
                    fontWeight="600"
                    fill={active ? "var(--pc-accent)" : "var(--pc-text-muted)"}
                  >
                    {e.label}
                  </text>
                </g>
              )}
            </g>
          );
        })}

        {workflow.steps.map((s) => {
          const p = pos.get(s.id);
          if (!p) return null;
          const sr = byStep.get(s.id);
          const c = statusColors(sr?.status);
          const selected = selectedStepId === s.id;
          return (
            <g
              key={s.id}
              transform={`translate(${p.x}, ${p.y})`}
              onClick={() => onSelectStep(s.id)}
              className="cursor-pointer"
            >
              <rect
                width={NODE_W}
                height={NODE_H}
                rx="10"
                fill={c.fill}
                stroke={selected ? "var(--pc-accent)" : c.stroke}
                strokeWidth={selected ? 2.5 : 1.5}
              />
              <text
                x="12"
                y="26"
                fontSize="13"
                fontWeight="600"
                fill="var(--pc-text)"
              >
                {s.label.length > 22 ? s.label.slice(0, 21) + "…" : s.label}
              </text>
              <text x="12" y="47" fontSize="11" fill="var(--pc-text-muted)">
                {s.id}
              </text>
              <text
                x={NODE_W - 12}
                y="47"
                textAnchor="end"
                fontSize="11"
                fontWeight="600"
                fill={c.badge}
              >
                {sr ? c.label : s.side_effect ? "Action" : "Step"}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
