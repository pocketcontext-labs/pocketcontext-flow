import type { StepRunRecord, WorkflowDef } from '../types';

interface Props {
  workflow: WorkflowDef;
  stepRuns: StepRunRecord[];
  selectedStepId: string | null;
  onSelectStep: (id: string) => void;
}

const NODE_W = 196;
const NODE_H = 66;
const GAP_X = 76;
const GAP_Y = 30;
const PAD = 24;

function statusColors(status?: string): { fill: string; stroke: string; badge: string; label: string } {
  switch (status) {
    case 'completed':
      return { fill: '#f0fdf4', stroke: '#16a34a', badge: '#15803d', label: 'Done' };
    case 'running':
      return { fill: '#eff6ff', stroke: '#2563eb', badge: '#2563eb', label: 'Running' };
    case 'waiting_approval':
      return { fill: '#fffbeb', stroke: '#d97706', badge: '#b45309', label: 'Approval' };
    case 'waiting_timer':
      return { fill: '#f5f3ff', stroke: '#7c3aed', badge: '#6d28d9', label: 'Waiting' };
    case 'failed':
      return { fill: '#fef2f2', stroke: '#dc2626', badge: '#b91c1c', label: 'Failed' };
    case 'needs_attention':
      return { fill: '#fff7ed', stroke: '#ea580c', badge: '#c2410c', label: 'Attention' };
    default:
      return { fill: '#ffffff', stroke: '#cbd5e1', badge: '#64748b', label: 'Idle' };
  }
}

export function FlowGraph({ workflow, stepRuns, selectedStepId, onSelectStep }: Props) {
  // Compute layered topological ranks (BFS from entry step).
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
  const maxRows = Math.max(1, ...Array.from(columns.values()).map((c) => c.length));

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
    <div className="graph-wrap">
      <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} style={{ display: 'block' }}>
        <defs>
          <marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
            <path d="M 0 1 L 10 5 L 0 9 z" fill="#94a3b8" />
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
          const active = byStep.get(e.from)?.status === 'completed' && byStep.has(e.to);
          return (
            <g key={`${e.from}-${e.to}-${i}`}>
              <path
                d={`M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}`}
                fill="none"
                stroke={active ? '#2563eb' : '#cbd5e1'}
                strokeWidth={active ? 2.5 : 2}
                markerEnd="url(#arrow)"
              />
              {e.label && (
                <text
                  x={cx}
                  y={(y1 + y2) / 2 - 6}
                  textAnchor="middle"
                  fontSize="11"
                  fontWeight="600"
                  fill="#475569"
                >
                  {e.label}
                </text>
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
              style={{ cursor: 'pointer' }}
            >
              <rect
                width={NODE_W}
                height={NODE_H}
                rx="11"
                fill={c.fill}
                stroke={selected ? '#1d4ed8' : c.stroke}
                strokeWidth={selected ? 2.5 : 1.75}
              />
              <text x="12" y="25" fontSize="13" fontWeight="700" fill="#0f172a">
                {s.label.length > 22 ? s.label.slice(0, 21) + '…' : s.label}
              </text>
              <text x="12" y="45" fontSize="11" fill="#64748b">
                {s.id}
              </text>
              <text x={NODE_W - 12} y="45" textAnchor="end" fontSize="11" fontWeight="700" fill={c.badge}>
                {sr ? c.label : s.side_effect ? 'Action' : 'Step'}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
