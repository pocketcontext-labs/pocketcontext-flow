import { useRef } from "react";
import { ArrowUpRight, Lightbulb } from "lucide-react";
import { helpContent, type HelpTopic } from "../helpContent";
import { isHelpHidden, setHelpHidden, useHelpPrefs } from "../helpPrefs";
import { useOpenGuide } from "./Help";

export const helpIds = {
  getStarted: "flow.get_started",
  page: (view: string) => `page.${view}`,
} as const;

/**
 * Drop / Crew-style "Don't show this again" checkbox.
 * Ticking it saves immediately while keeping the current card in place until
 * the user navigates away, so nothing jumps unexpectedly.
 */
export default function HideHelp({
  id,
  className,
}: {
  id: string;
  className?: string;
}) {
  const prefs = useHelpPrefs();
  return (
    <label className={`pc-hide-help${className ? ` ${className}` : ""}`}>
      <input
        type="checkbox"
        checked={isHelpHidden(prefs, id)}
        onChange={(e) => setHelpHidden(id, e.target.checked)}
      />
      <span>Don&apos;t show this again</span>
    </label>
  );
}

/**
 * Decides once per mount whether an auto-shown help banner should appear on
 * this visit. Checking "Don't show this again" leaves it visible until leaving.
 */
export function useHelpShown(id: string): boolean {
  const prefs = useHelpPrefs();
  const decided = useRef<boolean | null>(null);
  if (decided.current === null) {
    decided.current = !isHelpHidden(prefs, id);
  }
  return decided.current;
}

/**
 * Calm, dismissible first-time explainer card placed at the top of a page.
 */
export function PageExplainer({
  id,
  topic,
  title,
  summary,
  detail,
}: {
  id: string;
  topic: HelpTopic;
  title?: string;
  summary?: string;
  detail?: string;
}) {
  const shown = useHelpShown(id);
  const openGuide = useOpenGuide();
  if (!shown) return null;
  const entry = helpContent[topic];
  return (
    <aside
      className="rounded-xl border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] p-3.5 sm:p-4 flex flex-col gap-2.5"
      aria-label={`About ${title || entry.name}`}
    >
      <div className="flex items-start gap-2.5">
        <Lightbulb
          size={16}
          className="text-[var(--pc-accent)] shrink-0 mt-0.5"
          aria-hidden="true"
        />
        <div className="flex flex-col gap-1 min-w-0 text-xs sm:text-sm">
          <strong className="text-[var(--pc-text)] font-semibold">
            {title || `How ${entry.name} works`}
          </strong>
          <p className="text-[var(--pc-text-muted)] leading-relaxed">
            {summary || entry.what}
          </p>
          {(detail || entry.action) && (
            <p className="text-[var(--pc-text-muted)] leading-relaxed">
              {detail || entry.action}
            </p>
          )}
        </div>
      </div>
      <div className="flex items-center justify-between gap-3 flex-wrap pt-2 border-t border-[var(--pc-border)]">
        <HideHelp id={id} />
        <button
          type="button"
          onClick={() => openGuide(topic)}
          className="inline-flex items-center gap-1 text-xs font-medium text-[var(--pc-accent)] hover:underline bg-transparent border-0 p-0 cursor-pointer"
        >
          Read in Guide
          <ArrowUpRight size={13} aria-hidden="true" />
        </button>
      </div>
    </aside>
  );
}
