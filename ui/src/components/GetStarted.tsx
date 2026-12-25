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

function formatList(items: string[]): string {
  if (items.length === 0) return "";
  if (items.length === 1) return items[0];
  if (items.length === 2) return `${items[0]} and ${items[1]}`;
  return `${items.slice(0, -1).join(", ")}, and ${items[items.length - 1]}`;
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
  const hasExamples = Boolean(appInfo.manual?.examples?.length);

  const hasWebhooks = appInfo.webhooks.length > 0;
  const hasCrons = appInfo.crons.length > 0;
  const hasSecrets = appInfo.secrets.length > 0;
  const hasOAuth = appInfo.oauth2.length > 0;
  const hasSettings = appInfo.settings.length > 0;

  const requiredSecretsReady = appInfo.setup_summary.complete;
  const webhookSecretsReady = appInfo.webhooks.every((wh) => {
    if (!wh.secret_name) return true;
    return Boolean(
      appInfo.secrets.find((s) => s.name === wh.secret_name)?.configured,
    );
  });
  const oauthReady = appInfo.oauth2.every((o) => o.connected);
  const isSetupReady =
    requiredSecretsReady && webhookSecretsReady && oauthReady;

  const setupTitle = (() => {
    if (hasWebhooks || hasCrons) {
      if (hasSettings) return "Connect triggers & live settings";
      if (hasSecrets || hasOAuth) return "Connect triggers & credentials";
      return "Configure triggers";
    }
    if (hasSecrets || hasOAuth) {
      return hasSettings
        ? "Add connections & live settings"
        : "Connect external accounts";
    }
    if (hasSettings) return "Tune live workflow settings";
    return "Review workflow setup";
  })();

  const setupSummary = (() => {
    if (!isSetupReady) {
      const missing: string[] = [];
      if (!requiredSecretsReady) {
        const remaining = Math.max(
          1,
          appInfo.setup_summary.required_total -
            appInfo.setup_summary.required_ready,
        );
        missing.push(
          `add ${remaining} required ${remaining === 1 ? "secret" : "secrets"}`,
        );
      }
      if (!webhookSecretsReady) {
        missing.push("set a webhook signing secret to accept inbound events");
      }
      if (!oauthReady) {
        missing.push("connect your OAuth account");
      }
      const extras =
        hasCrons && hasSettings
          ? " You can also manage schedules and live settings there anytime."
          : hasCrons
            ? " You can also manage recurring schedules there anytime."
            : hasSettings
              ? " You can also tune live settings there anytime."
              : "";
      return `Open Setup to ${formatList(missing)}.${extras}`;
    }

    const readyLead =
      hasWebhooks && hasCrons
        ? "Your webhook and schedule triggers are ready."
        : hasWebhooks
          ? "Your inbound webhook is ready to accept events."
          : hasCrons
            ? "Scheduled runs are configured and ready."
            : hasSecrets || hasOAuth
              ? "Your required connections are configured and ready."
              : "No extra credentials or external triggers are required to run this workflow.";

    const followUp =
      hasSettings && (hasSecrets || hasOAuth)
        ? " You can update connections or tune live settings anytime in Setup."
        : hasSettings
          ? " You can tune live settings anytime in Setup."
          : hasSecrets || hasOAuth
            ? " You can update connections anytime in Setup."
            : hasWebhooks || hasCrons
              ? " You can review trigger details anytime in Setup."
              : "";

    return `${readyLead}${followUp}`;
  })();

  const steps = [
    {
      title: "Try a sample run",
      done: hasRun,
      summary: hasRun
        ? `You’ve run ${runs.length} ${runs.length === 1 ? "execution" : "executions"}. Click any run below to inspect its path and logs on the Workflow Map.`
        : hasExamples
          ? "Click Run Now and pick a sample preset to watch each step execute, branch, and log live on the Workflow Map."
          : "Click Run Now with sample JSON input to watch each step execute and log live on the Workflow Map.",
      ctaLabel: hasRun ? "Run another test" : "Run Now",
      onClick: onRunNow,
      primary: !hasRun,
    },
    {
      title:
        approvals.length > 0
          ? `Review ${approvals.length} waiting ${approvals.length === 1 ? "item" : "items"}`
          : "See how approvals work",
      done: hasCompletedRun && approvals.length === 0,
      summary:
        approvals.length > 0
          ? `${approvals.length} ${approvals.length === 1 ? "run is" : "runs are"} paused in Approvals waiting for your decision before continuing.`
          : hasCompletedRun
            ? "No runs are waiting for approval right now. Any step that pauses for human review appears in Approvals before continuing."
            : `Runs that pause for human review appear in Approvals so you can inspect the output and approve or reject before continuing.${hasSettings ? " You can also adjust live behavior anytime in Setup." : ""}`,
      ctaLabel: approvals.length > 0 ? "Open Approvals" : "View Approvals",
      onClick: onOpenApprovals,
      primary: hasRun && approvals.length > 0,
    },
    {
      title: setupTitle,
      done: isSetupReady,
      summary: setupSummary,
      ctaLabel: "Open Setup",
      onClick: onOpenSetup,
      primary: hasRun && approvals.length === 0 && !isSetupReady,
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
