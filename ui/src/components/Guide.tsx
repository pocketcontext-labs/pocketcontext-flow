import { useEffect, useState, type ReactNode } from "react";
import { ArrowUpRight, BookOpen, RotateCcw } from "lucide-react";
import {
  glossaryTopics,
  guideAnchor,
  helpContent,
  pageTopics,
  type HelpPageTopic,
  type HelpTopic,
} from "../helpContent";
import { showAllHelp, useHelpPrefs } from "../helpPrefs";
import { Button } from "./ui/primitives";

const flowSteps = [
  {
    title: "Trigger arrives",
    detail:
      "Start a run with Run Now, receive a signed Webhook from a form or service, or let Drop wake this app on a Schedule.",
  },
  {
    title: "Steps run durably",
    detail:
      "Each step’s input, output, and logs are saved in this app’s private SQLite database so nothing is lost if the app sleeps or restarts.",
  },
  {
    title: "Review when needed",
    detail:
      "Important branches can pause calmly in Approvals so you can inspect or bulk-approve items before syncing to external tools.",
  },
  {
    title: "Tune or fix anytime",
    detail:
      "Adjust thresholds and prompts live in Setup, replay from any step without duplicates, or send a secret-redacted bundle to your AI agent.",
  },
];

function Entry({
  topic,
  current,
  children,
}: {
  topic: HelpTopic;
  current: HelpTopic | null;
  children?: ReactNode;
}) {
  const entry = helpContent[topic];
  return (
    <div
      id={guideAnchor(topic)}
      className={`rounded-xl border p-4 flex flex-col gap-1.5 transition-colors scroll-mt-6 ${
        topic === current
          ? "border-[var(--pc-accent)] bg-[var(--pc-accent-soft)]/35"
          : "border-[var(--pc-border)] bg-[var(--pc-surface)]"
      }`}
    >
      <h3 className="text-sm font-semibold text-[var(--pc-text)]">
        {entry.name}
      </h3>
      <p className="text-xs sm:text-sm text-[var(--pc-text-muted)] leading-relaxed">
        {entry.what}
      </p>
      <p className="text-xs sm:text-sm text-[var(--pc-text-muted)] leading-relaxed">
        {entry.action}
      </p>
      {children}
    </div>
  );
}

export default function Guide({
  appName,
  focusTopic,
  onNavigateTab,
}: {
  appName: string;
  focusTopic: HelpTopic | null;
  onNavigateTab: (tab: HelpPageTopic) => void;
}) {
  const prefs = useHelpPrefs();
  const [resetNotice, setResetNotice] = useState("");

  useEffect(() => {
    if (!focusTopic) return;
    const target = document.getElementById(guideAnchor(focusTopic));
    target?.scrollIntoView?.({ block: "start", behavior: "smooth" });
  }, [focusTopic]);

  const openPages = Boolean(
    !focusTopic || (pageTopics as readonly string[]).includes(focusTopic),
  );
  const openGlossary = Boolean(
    !focusTopic || (glossaryTopics as readonly string[]).includes(focusTopic),
  );

  return (
    <div className="flex flex-col gap-5">
      <section
        className="pc-card p-5 flex flex-col gap-4"
        aria-labelledby="flow-guide-title"
      >
        <div className="flex flex-col gap-1">
          <div className="flex items-center gap-2">
            <BookOpen
              size={18}
              className="text-[var(--pc-accent)] shrink-0"
              aria-hidden="true"
            />
            <h2 id="flow-guide-title" className="text-base font-semibold">
              How {appName} works
            </h2>
          </div>
          <p className="text-sm text-[var(--pc-text-muted)]">
            PocketContext Flow turns a single automation into a private,
            durable app you can inspect, tune, and approve right in the browser.
          </p>
        </div>

        <ol className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3 p-0 list-none">
          {flowSteps.map((step, index) => (
            <li
              key={step.title}
              className="rounded-xl border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] p-3.5 flex flex-col gap-1.5"
            >
              <span
                aria-hidden="true"
                className="w-6 h-6 rounded-full bg-[var(--pc-accent-soft)] text-[var(--pc-accent)] text-xs font-bold grid place-items-center"
              >
                {index + 1}
              </span>
              <strong className="text-sm font-semibold text-[var(--pc-text)]">
                {step.title}
              </strong>
              <span className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
                {step.detail}
              </span>
            </li>
          ))}
        </ol>
      </section>

      <section
        className="pc-card p-5 flex flex-col gap-3"
        aria-labelledby="flow-guide-know"
      >
        <h2 id="flow-guide-know" className="text-base font-semibold">
          Good to know
        </h2>
        <ul className="flex flex-col gap-2.5 text-sm text-[var(--pc-text-muted)] pl-5 list-disc">
          <li>
            <strong className="text-[var(--pc-text)]">
              Secrets are write-only and encrypted.
            </strong>{" "}
            Keys saved in Setup are encrypted on this app’s private volume and
            are never sent back to the browser, error bundles, MCP, or backups.
          </li>
          <li>
            <strong className="text-[var(--pc-text)]">
              Safe to test without external accounts.
            </strong>{" "}
            Optional API keys and CRM URLs can stay empty — the automation runs
            cleanly in simulated mode until you are ready to connect real tools.
          </li>
          <li>
            <strong className="text-[var(--pc-text)]">
              Sleeps automatically on Drop.
            </strong>{" "}
            When idle, this app sleeps and uses zero compute credits; incoming
            webhooks, scheduled jobs, or opening this page wake it right back up.
          </li>
          <li>
            <strong className="text-[var(--pc-text)]">
              Need a reminder anywhere?
            </strong>{" "}
            Click any{" "}
            <span className="inline-grid place-items-center w-4 h-4 rounded-full border border-[var(--pc-border-strong)] text-[10px] font-bold align-middle mx-0.5">
              ?
            </span>{" "}
            button next to a heading or control for an instant plain-language
            explanation.
          </li>
        </ul>
      </section>

      <details open={openPages} className="pc-card p-5">
        <summary
          id="flow-guide-pages"
          className="text-base font-semibold cursor-pointer select-none text-[var(--pc-text)]"
        >
          Pages ({pageTopics.length})
        </summary>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 pt-3">
          {pageTopics.map((item) => (
            <Entry key={item} topic={item} current={focusTopic}>
              <button
                type="button"
                onClick={() => onNavigateTab(item)}
                className="inline-flex items-center gap-1 text-xs font-medium text-[var(--pc-accent)] hover:underline pt-1 bg-transparent border-0 p-0 cursor-pointer w-fit"
              >
                Open {helpContent[item].name}
                <ArrowUpRight size={13} aria-hidden="true" />
              </button>
            </Entry>
          ))}
        </div>
      </details>

      <details open={openGlossary} className="pc-card p-5">
        <summary
          id="flow-guide-words"
          className="text-base font-semibold cursor-pointer select-none text-[var(--pc-text)]"
        >
          Words Flow uses ({glossaryTopics.length})
        </summary>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 pt-3">
          {glossaryTopics.map((item) => (
            <Entry key={item} topic={item} current={focusTopic} />
          ))}
        </div>
      </details>

      <section
        className="pc-card p-5 flex items-center justify-between gap-3 flex-wrap"
        aria-labelledby="flow-guide-tips"
      >
        <div className="flex flex-col gap-1 min-w-0">
          <h3
            id="flow-guide-tips"
            className="text-sm font-semibold text-[var(--pc-text)]"
          >
            Tips &amp; walkthroughs
          </h3>
          <p className="text-xs text-[var(--pc-text-muted)]">
            {prefs.hiddenHelp.length > 0
              ? `${prefs.hiddenHelp.length} dismissed ${prefs.hiddenHelp.length === 1 ? "tip is" : "tips are"} currently hidden in this browser.`
              : "All first-time walkthroughs and page guides are currently enabled."}
          </p>
          {resetNotice && (
            <p role="status" className="text-xs text-[var(--pc-accent)] pt-0.5">
              {resetNotice}
            </p>
          )}
        </div>
        <Button
          variant="secondary"
          size="sm"
          disabled={prefs.hiddenHelp.length === 0}
          onClick={() => {
            showAllHelp();
            setResetNotice(
              "All tips, walkthroughs, and page guides will appear again.",
            );
          }}
        >
          <RotateCcw size={13} aria-hidden="true" />
          Show all tips again
        </Button>
      </section>
    </div>
  );
}
