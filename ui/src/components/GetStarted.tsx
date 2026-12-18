import { ArrowRight, BookOpen, Check, Sparkles } from "lucide-react";
import type { AppInfo, ApprovalRecord, RunRecord } from "../types";
import Help from "./Help";
import HideHelp, { helpIds, useHelpShown } from "./HideHelp";
import { Button } from "./ui/primitives";

interface Props {
  appInfo: AppInfo;
  runs: RunRecord[];
  approvals: ApprovalRecord[];
  onRunNow: () => void;
  onOpenApprovals: () => void;
  onOpenSetup: () => void;
  onOpenGuide: () => void;
}

/**
 * First-run onboarding card shown at the top of Activity until the user ticks
 * "Don't show this again". Mirrors Drop's Welcome checklist in plain language.
 */
export default function GetStarted({
  appInfo,
  runs,
  approvals,
  onRunNow,
  onOpenApprovals,
  onOpenSetup,
  onOpenGuide,
}: Props) {
  const shown = useHelpShown(helpIds.getStarted);
  if (!shown) return null;

  const hasRun = runs.length > 0;
  const hasCompletedRun = runs.some((r) => r.status === "completed");
  const hasWebhookReady =
    appInfo.webhooks.length > 0 &&
    appInfo.webhooks.every((wh) => {
      if (!wh.secret_name) return true;
      return Boolean(
        appInfo.secrets.find((s) => s.name === wh.secret_name)?.configured,
      );
    });

  const steps = [
    {
      title: "Try a sample run",
      done: hasRun,
      summary: hasRun
        ? `You’ve run ${runs.length} ${runs.length === 1 ? "execution" : "executions"}. Click any run below to see how it flowed across the map.`
        : "Click Run Now and pick a sample preset to watch this automation score, branch, and log every step live.",
      ctaLabel: hasRun ? "Run another test" : "Run Now",
      onClick: onRunNow,
      primary: !hasRun,
    },
    {
      title:
        approvals.length > 0
          ? `Review ${approvals.length} waiting ${approvals.length === 1 ? "item" : "items"}`
          : "See how manual review works",
      done: hasCompletedRun && approvals.length === 0,
      summary:
        approvals.length > 0
          ? `${approvals.length} high-value ${approvals.length === 1 ? "item is" : "items are"} paused for your review in Approvals before syncing.`
          : "High-value items pause for your approval by default, or you can switch Require Human Approval off in Setup.",
      ctaLabel: approvals.length > 0 ? "Open Approvals" : "Check Setup",
      onClick: approvals.length > 0 ? onOpenApprovals : onOpenSetup,
      primary: hasRun && approvals.length > 0,
    },
    {
      title: "Connect triggers & live settings",
      done: hasWebhookReady,
      summary: hasWebhookReady
        ? "Your inbound webhook is signed and active. You can also configure schedules in Drop or tune thresholds anytime."
        : "Set a Webhook Signing Secret to accept real inbound events, add optional API keys, or link Drop schedules.",
      ctaLabel: "Open Setup",
      onClick: onOpenSetup,
      primary: hasRun && approvals.length === 0 && !hasWebhookReady,
    },
  ];

  const doneCount = steps.filter((s) => s.done).length;

  return (
    <section
      className="pc-card p-5 flex flex-col gap-4"
      aria-labelledby="flow-get-started-title"
    >
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <div className="flex flex-col gap-1 min-w-0">
          <div className="flex items-center gap-1.5 flex-wrap">
            <Sparkles
              size={16}
              className="text-[var(--pc-accent)] shrink-0"
              aria-hidden="true"
            />
            <h2
              id="flow-get-started-title"
              className="text-base font-semibold"
            >
              Welcome to {appInfo.name}
            </h2>
            <Help topic="get-started" />
          </div>
          <p className="text-xs sm:text-sm text-[var(--pc-text-muted)]">
            First time here? Follow these three quick steps to test and connect
            your automation.
          </p>
        </div>
        <span className="pc-chip pc-chip--success">
          {doneCount} of {steps.length} done
        </span>
      </div>

      <ol className="grid grid-cols-1 md:grid-cols-3 gap-3 p-0 list-none">
        {steps.map((step, index) => (
          <li
            key={step.title}
            className={`rounded-xl border p-3.5 flex flex-col justify-between gap-3 ${
              step.done
                ? "border-[var(--pc-accent)]/35 bg-[var(--pc-accent-soft)]/30"
                : "border-[var(--pc-border)] bg-[var(--pc-surface-subtle)]"
            }`}
          >
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center gap-2">
                <span
                  aria-hidden="true"
                  className={`w-6 h-6 rounded-full text-xs font-bold grid place-items-center shrink-0 ${
                    step.done
                      ? "bg-[var(--pc-accent)] text-[var(--pc-accent-text)]"
                      : "bg-[var(--pc-surface)] border border-[var(--pc-border-strong)] text-[var(--pc-text)]"
                  }`}
                >
                  {step.done ? <Check size={13} /> : index + 1}
                </span>
                <strong className="text-sm font-semibold text-[var(--pc-text)]">
                  {step.title}
                </strong>
              </div>
              <p className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
                {step.summary}
              </p>
            </div>
            <div>
              <Button
                variant={step.primary ? "primary" : "secondary"}
                size="sm"
                onClick={step.onClick}
              >
                {step.ctaLabel}
                <ArrowRight size={13} aria-hidden="true" />
              </Button>
            </div>
          </li>
        ))}
      </ol>

      <div className="flex items-center justify-between gap-3 flex-wrap pt-2 border-t border-[var(--pc-border)]">
        <HideHelp id={helpIds.getStarted} />
        <button
          type="button"
          onClick={onOpenGuide}
          className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--pc-accent)] hover:underline bg-transparent border-0 p-0 cursor-pointer"
        >
          <BookOpen size={13} aria-hidden="true" />
          Open full Guide &amp; glossary
        </button>
      </div>
    </section>
  );
}
