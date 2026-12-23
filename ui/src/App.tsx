import { useEffect, useState, useCallback, useRef } from "react";
import {
  Activity,
  ArrowRight,
  BookOpen,
  Check,
  Clock,
  Copy,
  ExternalLink,
  Inbox,
  KeyRound,
  LifeBuoy,
  LogOut,
  Menu,
  Moon,
  Play,
  RefreshCw,
  RotateCcw,
  SlidersHorizontal,
  Sparkles,
  Sun,
  Terminal,
  Trash2,
  UserCheck,
  Webhook,
  Wrench,
  X,
} from "lucide-react";
import { api, type AuthState } from "./api";
import { ApprovalQueue } from "./components/ApprovalQueue";
import Brand from "./components/Brand";
import { FlowGraph } from "./components/FlowGraph";
import GetStarted from "./components/GetStarted";
import Guide from "./components/Guide";
import Help, { HelpGuideProvider } from "./components/Help";
import { helpIds, PageExplainer } from "./components/HideHelp";
import {
  AppToastRegion,
  Button,
  Dialog,
  DialogBackdrop,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
  Switch,
  toast,
} from "./components/ui/primitives";
import type { HelpTopic } from "./helpContent";
import type { AppInfo, ApprovalRecord, RunDetail, RunRecord } from "./types";

type Tab = "activity" | "approvals" | "setup" | "fix" | "guide";

const COLOR_SCHEME_KEY = "pocketcontext.flow.color-scheme";

function getInitialScheme(): "light" | "dark" {
  if (typeof window === "undefined") return "light";
  const saved = window.localStorage.getItem(COLOR_SCHEME_KEY);
  if (saved === "dark" || saved === "light") return saved;
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches
    ? "dark"
    : "light";
}

function statusChipClass(status: string): string {
  switch (status) {
    case "completed":
      return "pc-chip pc-chip--success";
    case "failed":
      return "pc-chip pc-chip--danger";
    case "needs_attention":
      return "pc-chip pc-chip--warn";
    case "waiting_approval":
      return "pc-chip pc-chip--review";
    case "waiting_timer":
      return "pc-chip pc-chip--purple";
    case "running":
    case "queued":
      return "pc-chip pc-chip--info";
    default:
      return "pc-chip pc-chip--muted";
  }
}

function humanStatus(status: string): string {
  switch (status) {
    case "completed":
      return "Completed";
    case "failed":
      return "Failed";
    case "needs_attention":
      return "Needs attention";
    case "waiting_approval":
      return "Waiting for approval";
    case "waiting_timer":
      return "Waiting on timer";
    case "running":
      return "Running";
    case "queued":
      return "Queued";
    case "cancelled":
      return "Cancelled";
    default:
      return status;
  }
}

function fmtTime(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString();
}

export function App() {
  const [scheme, setScheme] = useState<"light" | "dark">(getInitialScheme);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const drawerCloseRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!drawerOpen) return;
    drawerCloseRef.current?.focus();
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDrawerOpen(false);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [drawerOpen]);

  const [auth, setAuth] = useState<AuthState & { loaded: boolean }>({
    loaded: false,
    authenticated: false,
    local: false,
    email: "",
    owner_hint: "",
  });
  const [ssoPending, setSsoPending] = useState(false);
  const [codeSent, setCodeSent] = useState(false);
  const [loginCode, setLoginCode] = useState("");
  const [loginErr, setLoginErr] = useState("");
  const [loginBusy, setLoginBusy] = useState(false);
  const ssoHandledRef = useRef(false);

  const [tab, setTab] = useState<Tab>(() => {
    if (typeof window === "undefined") return "activity";
    const p = new URLSearchParams(window.location.search);
    const t = p.get("tab");
    if (t === "approvals") return "approvals";
    if (t === "runs" || t === "activity") return "activity";
    if (t === "setup") return "setup";
    if (t === "fix") return "fix";
    if (t === "guide") return "guide";
    if (p.get("approval_id")) return "approvals";
    return "activity";
  });
  const [appInfo, setAppInfo] = useState<AppInfo | null>(null);
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(() => {
    if (typeof window === "undefined") return null;
    return new URLSearchParams(window.location.search).get("run_id");
  });
  const [runDetail, setRunDetail] = useState<RunDetail | null>(null);
  const [selectedStepId, setSelectedStepId] = useState<string | null>(null);
  const [approvals, setApprovals] = useState<ApprovalRecord[]>([]);
  const [focusApprovalId, setFocusApprovalId] = useState<string | null>(() => {
    if (typeof window === "undefined") return null;
    return new URLSearchParams(window.location.search).get("approval_id");
  });
  const deepLinkAppliedRef = useRef<boolean>(
    typeof window !== "undefined" &&
      (new URLSearchParams(window.location.search).has("tab") ||
        new URLSearchParams(window.location.search).has("approval_id") ||
        new URLSearchParams(window.location.search).has("run_id")),
  );
  const [guideTopic, setGuideTopic] = useState<HelpTopic | null>(null);

  // Run now dialog
  const [showRunModal, setShowRunModal] = useState(false);
  const [manualInput, setManualInput] = useState("{}");
  const [selectedPreset, setSelectedPreset] = useState(0);

  // Replay dialog
  const [replayTarget, setReplayTarget] = useState<{
    runId: string;
    stepId: string;
    input: string;
  } | null>(null);

  // Setup state
  const [secretDrafts, setSecretDrafts] = useState<Record<string, string>>({});
  const [secretMsg, setSecretMsg] = useState<Record<string, string>>({});
  const [settingDrafts, setSettingDrafts] = useState<Record<string, unknown>>(
    {},
  );
  const [savingSettings, setSavingSettings] = useState(false);
  const [savingBoolName, setSavingBoolName] = useState<string | null>(null);
  const settingsInitializedRef = useRef(false);

  // AI & MCP state
  const [aiPromptText, setAiPromptText] = useState("");
  const [aiBundleText, setAiBundleText] = useState("");
  const [copiedPromptRunId, setCopiedPromptRunId] = useState<string | null>(null);
  const [mcpConnections, setMcpConnections] = useState<
    { id: string; name: string; created: number; expires: number }[]
  >([]);
  const [mcpCopied, setMcpCopied] = useState(false);
  const [revokingConnId, setRevokingConnId] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshed, setRefreshed] = useState(false);
  const refreshedTimerRef = useRef<number | null>(null);

  useEffect(() => {
    document.documentElement.dataset.colorScheme = scheme;
    try {
      window.localStorage.setItem(COLOR_SCHEME_KEY, scheme);
    } catch {
      // ignore storage errors
    }
  }, [scheme]);

  const notify = (title: string, description?: string) => {
    toast({ title, description });
  };

  const loadAuth = useCallback(async () => {
    try {
      const st = await api.authState();
      if (st.authenticated) {
        try {
          const next = window.sessionStorage.getItem("flow.post_login_redirect");
          if (next && next.startsWith("/oauth/authorize?")) {
            window.sessionStorage.removeItem("flow.post_login_redirect");
            window.location.replace(next);
            return;
          }
        } catch {
          // ignore storage errors
        }
      }
      setAuth({ loaded: true, ...st });
    } catch {
      setAuth({
        loaded: true,
        authenticated: false,
        local: false,
        email: "",
        owner_hint: "",
      });
    }
  }, []);

  const buildRunAgentPrompt = useCallback(
    (
      run: {
        id: string;
        status: string;
        current_step_id?: string;
        trigger_kind?: string;
        trigger_id?: string;
        created_at?: string;
        error?: string;
      },
      bundle?: Record<string, unknown>,
    ): string => {
      const origin =
        typeof window !== "undefined" &&
        window.location.origin &&
        window.location.origin !== "null"
          ? window.location.origin
          : "";
      const mcpURL = origin ? `${origin}/mcp` : "/mcp";
      const stepDef = appInfo?.workflow.steps.find(
        (s) => s.id === run.current_step_id,
      );
      const stepLabel =
        stepDef?.label && stepDef.label !== run.current_step_id
          ? ` (${stepDef.label})`
          : "";
      const statusLabel =
        run.status === "needs_attention"
          ? "Needs attention (paused safely)"
          : "Failed";

      const lines: string[] = [
        "Investigate this PocketContext Flow workflow run failure, identify the root cause, and recommend the fix and recovery steps before making any live changes.",
        "",
        "## Failed Workflow Run",
      ];
      if (appInfo) {
        lines.push(
          `- Workflow app: ${appInfo.name} (\`${appInfo.slug}\`, v${appInfo.version}, graph \`${appInfo.graph_version}\`)`,
        );
      }
      if (origin) {
        lines.push(`- Flow instance: ${origin} (MCP: ${mcpURL})`);
      }
      lines.push(
        `- Run ID: \`${run.id}\``,
        `- Status: ${run.status} (${statusLabel})`,
      );
      if (run.current_step_id) {
        lines.push(`- Step: \`${run.current_step_id}\`${stepLabel}`);
      }
      if (run.trigger_kind) {
        lines.push(
          `- Trigger: ${run.trigger_kind}${run.trigger_id ? ` (${run.trigger_id})` : ""}`,
        );
      }
      if (run.created_at) {
        lines.push(`- Started at: ${run.created_at}`);
      }
      if (run.error) {
        const errFence = run.error.includes("```") ? "````" : "```";
        lines.push(
          "",
          "## Error (secrets redacted)",
          `${errFence}text`,
          run.error,
          errFence,
        );
      }
      if (bundle) {
        const bundleJSON = JSON.stringify(bundle, null, 2);
        const fence = bundleJSON.includes("```") ? "````" : "```";
        lines.push(
          "",
          "## Error bundle (secrets redacted)",
          `${fence}json`,
          bundleJSON,
          fence,
        );
      }
      const stepArg = run.current_step_id
        ? `, step_id="${run.current_step_id}"`
        : "";
      lines.push(
        "",
        "## Investigation checklist",
        `1. If connected via Flow MCP (${mcpURL}), inspect live run details using \`flow_get_run\` (run_id="${run.id}"), \`flow_error_bundle\` (run_id="${run.id}"), and \`flow_overview\` (or use the redacted error bundle included above).`,
        "2. If also connected to Drop MCP, inspect `drop_read` (`status`, `events`, `inbox`) for this app to check runtime health or recent deployments.",
        "3. Explain the likely root cause (input schema mismatch, workflow code bug, upstream API error, or setting/secret configuration) and write a local `flowtest` regression test if a code change is needed.",
        `4. Recommend concrete recovery steps (settings update, code fix + redeploy, or partial replay via \`flow_replay_run\`(run_id="${run.id}"${stepArg}) without duplicating completed earlier steps). Do not run mutating or live actions until I confirm.`,
      );
      return lines.join("\n");
    },
    [appInfo],
  );

  const copyRunPrompt = useCallback(
    async (run: {
      id: string;
      status: string;
      current_step_id?: string;
      trigger_kind?: string;
      trigger_id?: string;
      created_at?: string;
      error?: string;
    }) => {
      const b = await api.getAIBundle(run.id);
      const bundleJSON = JSON.stringify(b, null, 2);
      const prompt = buildRunAgentPrompt(run, b);
      setAiBundleText(bundleJSON);
      setAiPromptText(prompt);
      setCopiedPromptRunId(run.id);
      window.setTimeout(() => {
        setCopiedPromptRunId((cur) => (cur === run.id ? null : cur));
      }, 1800);
      try {
        await navigator.clipboard?.writeText(prompt);
        notify(
          "Prompt copied",
          "Includes MCP tool hints and secret-redacted error context.",
        );
      } catch {
        notify(
          "Prompt ready",
          "Clipboard unavailable — copy the prompt from the panel below.",
        );
      }
    },
    [buildRunAgentPrompt, notify],
  );

  const loadAll = useCallback(async () => {
    try {
      const [info, runsRes, apprRes, connRes] = await Promise.all([
        api.getApp(),
        api.listRuns(),
        api.listApprovals("pending"),
        api.listMCPConnections().catch(() => ({ connections: [] })),
      ]);
      setAppInfo(info);
      setRuns(runsRes.runs || []);
      setApprovals(apprRes.approvals || []);
      setMcpConnections(connRes.connections || []);
      if (!settingsInitializedRef.current) {
        const drafts: Record<string, unknown> = {};
        for (const s of info.settings) drafts[s.name] = s.value;
        setSettingDrafts(drafts);
        settingsInitializedRef.current = true;
      } else {
        // Keep bool switches synced with server without clobbering active text edits.
        setSettingDrafts((prev) => {
          const next = { ...prev };
          for (const s of info.settings) {
            if (s.kind === "bool" || !(s.name in next)) {
              next[s.name] = s.value;
            }
          }
          return next;
        });
      }
      const firstPreset =
        info.manual?.examples?.[0]?.input_json || info.manual?.example_json;
      if (firstPreset && manualInput === "{}") {
        setManualInput(firstPreset);
      }
      if (!selectedRunId && runsRes.runs?.length) {
        setSelectedRunId(runsRes.runs[0].id);
      }
      if (!deepLinkAppliedRef.current && !info.setup_summary.complete && runsRes.runs?.length === 0) {
        setTab("setup");
      }
    } catch {
      // ignore transient errors
    }
  }, [manualInput, selectedRunId]);

  const loadRunDetail = useCallback(async (id: string) => {
    try {
      const det = await api.getRun(id);
      setRunDetail(det);
    } catch {
      // ignore
    }
  }, []);

  const handleRefresh = useCallback(async () => {
    if (refreshing) return;
    if (refreshedTimerRef.current !== null) {
      window.clearTimeout(refreshedTimerRef.current);
      refreshedTimerRef.current = null;
    }
    setRefreshing(true);
    setRefreshed(false);
    const minSpin = new Promise((resolve) => window.setTimeout(resolve, 700));
    try {
      await Promise.all([
        loadAll(),
        selectedRunId ? loadRunDetail(selectedRunId) : Promise.resolve(),
        minSpin,
      ]);
      setRefreshed(true);
      refreshedTimerRef.current = window.setTimeout(() => {
        setRefreshed(false);
        refreshedTimerRef.current = null;
      }, 1200);
    } finally {
      setRefreshing(false);
    }
  }, [refreshing, loadAll, loadRunDetail, selectedRunId]);

  useEffect(() => {
    const hash = window.location.hash;
    if (!ssoHandledRef.current && hash.startsWith("#")) {
      const params = new URLSearchParams(hash.slice(1));
      const code = params.get("code");
      const state = params.get("state");
      if (code && state) {
        ssoHandledRef.current = true;
        window.history.replaceState(
          null,
          "",
          window.location.pathname + window.location.search,
        );
        setSsoPending(true);
        api
          .completeDropSSO(code, state)
          .catch((e) => {
            setLoginErr(
              (e as Error).message ||
                "Could not complete Drop sign-in. Try again or use an email code.",
            );
          })
          .finally(() => {
            setSsoPending(false);
            void loadAuth();
          });
        return;
      }
    }
    void loadAuth();
  }, [loadAuth]);

  useEffect(() => {
    if (!auth.authenticated) return;
    void loadAll();
    const es = new EventSource("/api/v1/events");
    es.addEventListener("update", () => {
      void loadAll();
      if (selectedRunId) void loadRunDetail(selectedRunId);
    });
    return () => es.close();
  }, [auth.authenticated, loadAll, loadRunDetail, selectedRunId]);

  useEffect(() => {
    if (auth.authenticated && selectedRunId) {
      void loadRunDetail(selectedRunId);
    }
  }, [auth.authenticated, selectedRunId, loadRunDetail]);

  if (!auth.loaded || ssoPending) {
    return (
      <main className="min-h-dvh grid place-items-center p-6 bg-[var(--pc-bg)]">
        <section className="pc-card w-full max-w-[410px] p-7 space-y-4">
          <Brand />
          <p role="status" className="text-sm text-[var(--pc-text-muted)] m-0">
            {ssoPending
              ? "Signing in with Drop…"
              : "Loading PocketContext Flow…"}
          </p>
        </section>
        <AppToastRegion />
      </main>
    );
  }

  if (!auth.authenticated) {
    const ssoHref = auth.sso_path || "/api/drop/sign-in";
    return (
      <main className="min-h-dvh grid place-items-center p-6 bg-[var(--pc-bg)]">
        <section
          className="pc-card w-full max-w-[410px] p-7 space-y-5"
          aria-labelledby="sign-in-title"
        >
          <Brand />
          <div>
            <h1
              id="sign-in-title"
              className="text-2xl font-semibold tracking-tight m-0"
            >
              Sign in
            </h1>
            <p className="text-sm text-[var(--pc-text-muted)] mt-1 mb-0">
              Access {auth.app_name || "your PocketContext Flow automation"}.
            </p>
          </div>

          {!codeSent ? (
            <div className="space-y-3">
              {auth.sso_enabled && (
                <>
                  <a
                    className="pc-btn pc-btn--primary w-full no-underline"
                    href={ssoHref}
                  >
                    Sign in with Drop
                  </a>
                  <p className="text-xs text-[var(--pc-text-muted)] text-center m-0">
                    One-click sign-in via your Drop account (
                    {auth.owner_hint || "owner"}).
                  </p>
                  <div className="relative py-1">
                    <div className="border-t border-[var(--pc-border)]" />
                  </div>
                </>
              )}
              {!auth.sso_enabled && (
                <p className="text-sm text-[var(--pc-text-muted)] m-0">
                  We’ll send a one-time 6-digit login code to{" "}
                  <strong className="text-[var(--pc-text)]">
                    {auth.owner_hint || "your verified email"}
                  </strong>
                  .
                </p>
              )}
              <Button
                variant={auth.sso_enabled ? "secondary" : "primary"}
                className="w-full"
                disabled={loginBusy}
                onClick={async () => {
                  setLoginErr("");
                  setLoginBusy(true);
                  try {
                    await api.sendCode();
                    setCodeSent(true);
                  } catch (e) {
                    setLoginErr((e as Error).message);
                  } finally {
                    setLoginBusy(false);
                  }
                }}
              >
                {auth.sso_enabled
                  ? "Use a 6-digit email code instead"
                  : "Email me a 6-digit code"}
              </Button>
            </div>
          ) : (
            <form
              className="space-y-4"
              onSubmit={async (e) => {
                e.preventDefault();
                setLoginErr("");
                setLoginBusy(true);
                try {
                  await api.verifyCode(loginCode.trim());
                  await loadAuth();
                } catch (err) {
                  setLoginErr((err as Error).message);
                } finally {
                  setLoginBusy(false);
                }
              }}
            >
              <p className="text-sm text-[var(--pc-text-muted)] m-0">
                Enter the 6-digit code sent to{" "}
                <strong className="text-[var(--pc-text)]">
                  {auth.owner_hint}
                </strong>
                .
              </p>
              <label className="block space-y-1.5 text-sm font-medium">
                <span>6-digit code</span>
                <input
                  required
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  maxLength={6}
                  placeholder="123456"
                  className="pc-input"
                  value={loginCode}
                  onChange={(e) => setLoginCode(e.target.value)}
                />
              </label>
              <Button
                variant="primary"
                type="submit"
                disabled={loginBusy}
                className="w-full"
              >
                Sign in
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="w-full"
                onClick={() => {
                  setCodeSent(false);
                  setLoginCode("");
                  setLoginErr("");
                }}
              >
                Send a new code
              </Button>
            </form>
          )}

          {loginErr && (
            <p
              role="alert"
              className="text-sm text-[var(--pc-danger)] bg-[var(--pc-danger-soft)] rounded-lg px-3 py-2 m-0"
            >
              {loginErr}
            </p>
          )}
        </section>
        <AppToastRegion />
      </main>
    );
  }

  const failingRuns = runs.filter(
    (r) => r.status === "failed" || r.status === "needs_attention",
  );

  const navItems: {
    id: Tab;
    label: string;
    icon: typeof Activity;
    badge?: number | string;
    badgeTone?: "accent" | "review" | "warn" | "danger";
  }[] = [
    {
      id: "activity",
      label: "Activity",
      icon: Activity,
    },
    {
      id: "approvals",
      label: "Approvals",
      icon: Inbox,
      badge: approvals.length > 0 ? approvals.length : undefined,
      badgeTone: "review",
    },
    {
      id: "setup",
      label: "Setup",
      icon: SlidersHorizontal,
      badge: appInfo && !appInfo.setup_summary.complete ? "Required" : undefined,
      badgeTone: "warn",
    },
    {
      id: "fix",
      label: "AI & MCP",
      icon: Wrench,
      badge: failingRuns.length > 0 ? failingRuns.length : undefined,
      badgeTone: "danger",
    },
    {
      id: "guide",
      label: "Guide",
      icon: BookOpen,
    },
  ];

  const selectTab = (next: Tab) => {
    setTab(next);
    setDrawerOpen(false);
    if (next !== "guide") {
      setGuideTopic(null);
    }
  };

  const openGuide = (topic?: HelpTopic) => {
    setGuideTopic(topic ?? null);
    setTab("guide");
    setDrawerOpen(false);
  };

  const renderNav = () => (
    <nav className="flex flex-col gap-1">
      {navItems.map((item) => {
        const Icon = item.icon;
        const active = tab === item.id;
        return (
          <button
            key={item.id}
            type="button"
            onClick={() => selectTab(item.id)}
            className={`flex items-center justify-between gap-2.5 rounded-lg px-3 py-2 text-sm font-medium border-0 cursor-pointer transition ${
              active
                ? "bg-[var(--pc-accent-soft)] text-[var(--pc-accent)]"
                : "bg-transparent text-[var(--pc-text-muted)] hover:bg-[var(--pc-surface-subtle)] hover:text-[var(--pc-text)]"
            }`}
          >
            <span className="flex items-center gap-2.5">
              <Icon size={16} />
              {item.label}
            </span>
            {item.badge !== undefined && (
              <span
                className={`rounded-full px-1.5 py-0.5 text-[10px] font-bold ${
                  item.badgeTone === "danger"
                    ? "bg-[var(--pc-danger-soft)] text-[var(--pc-danger)]"
                    : item.badgeTone === "review"
                      ? "bg-[var(--pc-review-soft)] text-[var(--pc-review)]"
                      : item.badgeTone === "warn"
                        ? "bg-[var(--pc-warn-soft)] text-[var(--pc-warn)]"
                        : "bg-[var(--pc-accent)] text-[var(--pc-accent-text)]"
                }`}
              >
                {item.badge}
              </span>
            )}
          </button>
        );
      })}
    </nav>
  );

  const generateWebhookSecret = () => {
    const bytes = new Uint8Array(24);
    window.crypto.getRandomValues(bytes);
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
    return `whsec_${hex}`;
  };

  const renderSecretControls = (
    sec: AppInfo["secrets"][number],
    opts?: { allowGenerate?: boolean; helpTopic?: HelpTopic },
  ) => (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <strong className="text-sm inline-flex items-center">
            {sec.label}
            {opts?.helpTopic && <Help topic={opts.helpTopic} />}
          </strong>
          {sec.required && <span className="pc-chip pc-chip--info">Required</span>}
          {sec.configured && (
            <span className="pc-chip pc-chip--success">
              Saved ({sec.hint})
            </span>
          )}
        </div>
        {sec.help_url && (
          <a
            href={sec.help_url}
            target="_blank"
            rel="noreferrer"
            className="text-xs text-[var(--pc-accent)] hover:underline inline-flex items-center gap-1"
          >
            Where to find this <ExternalLink size={12} />
          </a>
        )}
      </div>
      {sec.description && (
        <p className="text-xs text-[var(--pc-text-muted)] m-0">
          {sec.description}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <input
          type="password"
          className="pc-input max-w-sm"
          placeholder={
            sec.configured
              ? "Enter new value to replace…"
              : sec.placeholder || "Paste key here…"
          }
          value={secretDrafts[sec.name] || ""}
          onChange={(e) =>
            setSecretDrafts({
              ...secretDrafts,
              [sec.name]: e.target.value,
            })
          }
        />
        <Button
          variant="primary"
          size="sm"
          disabled={!secretDrafts[sec.name]}
          onClick={async () => {
            try {
              await api.saveSecret(sec.name, secretDrafts[sec.name]);
              setSecretDrafts({ ...secretDrafts, [sec.name]: "" });
              setSecretMsg({ ...secretMsg, [sec.name]: "Saved securely." });
              notify("Secret saved", sec.label);
              await loadAll();
            } catch (e) {
              setSecretMsg({
                ...secretMsg,
                [sec.name]: (e as Error).message,
              });
            }
          }}
        >
          Save
        </Button>
        {opts?.allowGenerate && (
          <Button
            variant="secondary"
            size="sm"
            onClick={async () => {
              const generated = generateWebhookSecret();
              try {
                await api.saveSecret(sec.name, generated);
                void navigator.clipboard?.writeText(generated);
                setSecretDrafts({ ...secretDrafts, [sec.name]: "" });
                setSecretMsg({
                  ...secretMsg,
                  [sec.name]:
                    "Generated, saved, and copied to clipboard (paste it in your webhook sender).",
                });
                notify(
                  "Signing secret generated & copied",
                  "Paste it into your webhook sender now — it won’t be shown again.",
                );
                await loadAll();
              } catch (e) {
                setSecretMsg({
                  ...secretMsg,
                  [sec.name]: (e as Error).message,
                });
              }
            }}
          >
            <Sparkles size={13} /> {sec.configured ? "Rotate" : "Generate"}
          </Button>
        )}
        {sec.has_test && sec.configured && (
          <Button
            variant="secondary"
            size="sm"
            onClick={async () => {
              const res = await api.testSecret(sec.name);
              const msg = res.ok
                ? res.message || "Connected!"
                : `Failed: ${res.error}`;
              setSecretMsg({ ...secretMsg, [sec.name]: msg });
            }}
          >
            Test
          </Button>
        )}
        {sec.configured && (
          <Button
            variant="danger"
            size="sm"
            onClick={async () => {
              await api.deleteSecret(sec.name);
              setSecretMsg({ ...secretMsg, [sec.name]: "Removed." });
              notify("Secret removed", sec.label);
              await loadAll();
            }}
          >
            <Trash2 size={13} /> Remove
          </Button>
        )}
      </div>
      {secretMsg[sec.name] && (
        <p className="text-xs text-[var(--pc-text-muted)] m-0">
          {secretMsg[sec.name]}
        </p>
      )}
    </div>
  );

  return (
    <HelpGuideProvider value={openGuide}>
    <div className="min-h-dvh flex bg-[var(--pc-bg)] text-[var(--pc-text)]">
      {/* Desktop sidebar */}
      <aside className="hidden md:flex md:sticky md:top-0 md:h-dvh md:overflow-y-auto md:w-60 md:flex-col border-r border-[var(--pc-border)] bg-[var(--pc-surface)] p-4 justify-between shrink-0">
        <div className="space-y-6">
          <div className="px-1">
            <button
              type="button"
              onClick={() => selectTab("activity")}
              aria-label="PocketContext Flow home"
              className="text-left bg-transparent border-0 p-0 cursor-pointer rounded-lg hover:opacity-85 transition-opacity focus-visible:outline-2 focus-visible:outline-[var(--pc-accent)] focus-visible:outline-offset-2"
            >
              <Brand />
            </button>
          </div>
          {renderNav()}
        </div>

        <div className="flex flex-col gap-1.5 pt-4 border-t border-[var(--pc-border)]">
          {appInfo?.manage_url && (
            <a
              href={appInfo.manage_url}
              target="_blank"
              rel="noreferrer"
              className="pc-btn pc-btn--ghost pc-btn--sm w-full justify-start no-underline"
            >
              <ExternalLink size={15} /> Manage in Drop
            </a>
          )}
          {appInfo?.support_url && (
            <a
              href={appInfo.support_url}
              target="_blank"
              rel="noreferrer"
              className="pc-btn pc-btn--ghost pc-btn--sm w-full justify-start no-underline"
            >
              <LifeBuoy size={15} /> Help &amp; Bug Reports
            </a>
          )}
          <Button
            variant="ghost"
            size="sm"
            className="w-full justify-start"
            onClick={() => setScheme((s) => (s === "dark" ? "light" : "dark"))}
          >
            {scheme === "dark" ? <Sun size={15} /> : <Moon size={15} />}
            {scheme === "dark" ? "Light theme" : "Dark theme"}
          </Button>
          {auth.email && !auth.local && (
            <div className="px-2.5 pt-1 text-xs text-[var(--pc-text-muted)] break-all">
              {auth.email}
            </div>
          )}
          {!auth.local && (
            <Button
              variant="secondary"
              size="sm"
              className="w-full"
              onClick={async () => {
                await api.logout();
                await loadAuth();
              }}
            >
              <LogOut size={14} /> Sign out
            </Button>
          )}
        </div>
      </aside>

      {/* Mobile Slide-Over Navigation Drawer (Drop style) */}
      {drawerOpen && (
        <div
          className="md:hidden fixed inset-0 z-50 flex"
          role="dialog"
          aria-modal="true"
          aria-label="Navigation menu"
        >
          <div
            className="fixed inset-0 bg-black/50 backdrop-blur-[2px]"
            onClick={() => setDrawerOpen(false)}
          />
          <aside className="relative z-10 w-72 max-w-[85vw] h-full bg-[var(--pc-surface)] border-r border-[var(--pc-border)] flex flex-col shadow-2xl">
            <div className="p-4 border-b border-[var(--pc-border)] flex items-center justify-between gap-2">
              <button
                type="button"
                onClick={() => selectTab("activity")}
                aria-label="PocketContext Flow home"
                className="text-left bg-transparent border-0 p-0 cursor-pointer rounded-lg"
              >
                <Brand />
              </button>
              <button
                ref={drawerCloseRef}
                type="button"
                className="pc-btn pc-btn--ghost pc-btn--icon"
                aria-label="Close navigation"
                onClick={() => setDrawerOpen(false)}
              >
                <X size={16} aria-hidden="true" />
              </button>
            </div>
            <div className="flex-1 overflow-y-auto p-3">{renderNav()}</div>
            <div className="p-3 border-t border-[var(--pc-border)] flex flex-col gap-1.5">
              {appInfo?.manage_url && (
                <a
                  href={appInfo.manage_url}
                  target="_blank"
                  rel="noreferrer"
                  className="pc-btn pc-btn--ghost pc-btn--sm w-full justify-start no-underline"
                >
                  <ExternalLink size={15} /> Manage in Drop
                </a>
              )}
              {appInfo?.support_url && (
                <a
                  href={appInfo.support_url}
                  target="_blank"
                  rel="noreferrer"
                  className="pc-btn pc-btn--ghost pc-btn--sm w-full justify-start no-underline"
                >
                  <LifeBuoy size={15} /> Help &amp; Bug Reports
                </a>
              )}
              <Button
                variant="ghost"
                size="sm"
                className="w-full justify-start"
                onClick={() =>
                  setScheme((s) => (s === "dark" ? "light" : "dark"))
                }
              >
                {scheme === "dark" ? <Sun size={15} /> : <Moon size={15} />}
                {scheme === "dark" ? "Light theme" : "Dark theme"}
              </Button>
              {auth.email && !auth.local && (
                <div className="px-2.5 pt-1 text-xs text-[var(--pc-text-muted)] break-all">
                  {auth.email}
                </div>
              )}
              {!auth.local && (
                <Button
                  variant="secondary"
                  size="sm"
                  className="w-full"
                  onClick={async () => {
                    setDrawerOpen(false);
                    await api.logout();
                    await loadAuth();
                  }}
                >
                  <LogOut size={14} aria-hidden="true" /> Sign out
                </Button>
              )}
            </div>
          </aside>
        </div>
      )}

      {/* Main area */}
      <div className="flex-1 min-w-0 flex flex-col">
        {/* Mobile sticky top bar (Drop style) */}
        <header className="md:hidden sticky top-0 z-40 flex items-center justify-between gap-2 px-3 py-2.5 border-b border-[var(--pc-border)] bg-[var(--pc-surface)]">
          <div className="flex items-center gap-2 min-w-0">
            <span className="relative inline-flex shrink-0">
              <Button
                variant="ghost"
                size="icon"
                aria-label="Open navigation"
                aria-expanded={drawerOpen}
                onClick={() => setDrawerOpen(true)}
              >
                <Menu size={18} aria-hidden="true" />
              </Button>
              {(approvals.length > 0 || failingRuns.length > 0) && (
                <span
                  aria-hidden="true"
                  className={`pointer-events-none absolute -top-0.5 -right-0.5 min-w-[16px] h-4 px-1 rounded-full text-[10px] font-bold grid place-items-center ${
                    failingRuns.length > 0
                      ? "bg-[var(--pc-danger)] text-white"
                      : "bg-[var(--pc-review)] text-white"
                  }`}
                >
                  {approvals.length + failingRuns.length > 99
                    ? "99+"
                    : approvals.length + failingRuns.length}
                </span>
              )}
            </span>
            <button
              type="button"
              onClick={() => selectTab("activity")}
              aria-label="PocketContext Flow home"
              className="text-left bg-transparent border-0 p-0 cursor-pointer rounded-lg min-w-0"
            >
              <Brand />
            </button>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <Button
              variant="primary"
              size="sm"
              onClick={() => setShowRunModal(true)}
            >
              <Play size={13} /> Run
            </Button>
            <Button
              variant="ghost"
              size="icon"
              aria-label={
                scheme === "dark"
                  ? "Switch to light theme"
                  : "Switch to dark theme"
              }
              onClick={() =>
                setScheme((s) => (s === "dark" ? "light" : "dark"))
              }
            >
              {scheme === "dark" ? (
                <Sun size={16} aria-hidden="true" />
              ) : (
                <Moon size={16} aria-hidden="true" />
              )}
            </Button>
          </div>
        </header>

        <main className="flex-1 p-4 sm:p-6 lg:p-8 max-w-6xl w-full mx-auto space-y-5">
          {/* Page header */}
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="space-y-1 min-w-0">
              <div className="flex flex-wrap items-center gap-2.5">
                <h1 className="text-2xl font-semibold tracking-tight m-0">
                  {appInfo?.name || "PocketContext Flow"}
                </h1>
                <span
                  className={
                    appInfo?.local
                      ? "pc-chip pc-chip--info"
                      : "pc-chip pc-chip--success"
                  }
                >
                  {appInfo?.local ? "Local" : "Hosted on Drop"}
                </span>
                {appInfo && (
                  <span className="text-xs text-[var(--pc-text-muted)]">
                    v{appInfo.version} · graph {appInfo.graph_version}
                  </span>
                )}
              </div>
              {appInfo?.description && (
                <p className="text-sm text-[var(--pc-text-muted)] m-0">
                  {appInfo.description}
                </p>
              )}
            </div>
            <div className="hidden md:flex items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                className="min-w-[112px]"
                disabled={refreshing}
                onClick={() => void handleRefresh()}
              >
                {refreshing ? (
                  <>
                    <RefreshCw size={14} className="pc-spin-refresh" /> Refreshing…
                  </>
                ) : refreshed ? (
                  <>
                    <Check size={14} className="text-[var(--pc-accent)]" /> Updated
                  </>
                ) : (
                  <>
                    <RefreshCw size={14} /> Refresh
                  </>
                )}
              </Button>
              <div className="flex items-center gap-1">
                <Button
                  variant="primary"
                  onClick={() => setShowRunModal(true)}
                >
                  <Play size={15} /> Run Now
                </Button>
                <Help topic="run-now" />
              </div>
            </div>
          </div>

          {/* Compact single-line approval queue indicator (never buries Activity) */}
          {approvals.length > 0 && tab !== "approvals" && (
            <div className="pc-card px-4 py-2.5 flex flex-wrap items-center justify-between gap-3 border-[var(--pc-review-border)] bg-[var(--pc-review-soft)]/55">
              <div className="flex items-center gap-2.5 text-sm">
                <span className="pc-chip pc-chip--review">
                  <UserCheck size={12} /> {approvals.length} waiting
                </span>
                <span className="text-[var(--pc-text)] font-medium">
                  {approvals.length === 1
                    ? approvals[0].title
                    : `${approvals.length} items ready for your review`}
                </span>
              </div>
              <Button
                variant="primary"
                size="sm"
                onClick={() => selectTab("approvals")}
              >
                Review queue <ArrowRight size={14} />
              </Button>
            </div>
          )}

          {/* TAB: APPROVALS QUEUE (scalable for hundreds of items) */}
          {tab === "approvals" && (
            <div className="flex flex-col gap-5">
              <PageExplainer id={helpIds.page("approvals")} topic="approvals" />
              <ApprovalQueue
              approvals={approvals}
              initialSelectedId={focusApprovalId}
              onDecide={async (id, approved, note) => {
                await api.decideApproval(id, approved, note);
                notify(
                  approved ? "Approved" : "Rejected",
                  approved ? "Workflow resumed." : "Decision recorded.",
                );
                await loadAll();
              }}
              onBulkDecide={async (ids, approved, note) => {
                let done = 0;
                for (const id of ids) {
                  try {
                    await api.decideApproval(id, approved, note);
                    done++;
                  } catch {
                    // continue processing remaining selected approvals
                  }
                }
                notify(
                  approved ? `Approved ${done} items` : `Rejected ${done} items`,
                  approved
                    ? "Workflows resumed."
                    : "Decisions recorded.",
                );
                await loadAll();
              }}
              onInspectRun={(runId) => {
                setSelectedRunId(runId);
                setSelectedStepId(null);
                selectTab("activity");
              }}
            />
            </div>
          )}

          {/* TAB 1: ACTIVITY */}
          {tab === "activity" && appInfo && (
            <div className="flex flex-col gap-5">
              <GetStarted
                appInfo={appInfo}
                runs={runs}
                approvals={approvals}
                onRunNow={() => setShowRunModal(true)}
                onOpenApprovals={() => selectTab("approvals")}
                onOpenSetup={() => selectTab("setup")}
                onOpenGuide={() => openGuide()}
              />

              <section className="pc-card p-5 flex flex-col gap-3">
                <div>
                  <h2 className="text-base font-semibold inline-flex items-center">
                    Workflow Map
                    <Help topic="workflow-map" />
                  </h2>
                  <p className="text-xs text-[var(--pc-text-muted)] mt-0.5">
                    Click any step to inspect what happened in the selected run.
                  </p>
                </div>
                <FlowGraph
                  workflow={appInfo.workflow}
                  stepRuns={runDetail?.steps || []}
                  selectedStepId={selectedStepId}
                  onSelectStep={(id) => setSelectedStepId(id)}
                />
              </section>

              <div className="grid grid-cols-1 lg:grid-cols-[320px_1fr] gap-5 items-start">
                <section className="pc-card p-5 flex flex-col gap-3">
                  <div className="flex items-center justify-between">
                    <h2 className="text-base font-semibold inline-flex items-center">
                      Recent Runs ({runs.length})
                      <Help topic="runs" />
                    </h2>
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label="Refresh runs"
                      disabled={refreshing}
                      onClick={() => void handleRefresh()}
                    >
                      {refreshing ? (
                        <RefreshCw size={13} className="pc-spin-refresh" />
                      ) : refreshed ? (
                        <Check size={13} className="text-[var(--pc-accent)]" />
                      ) : (
                        <RefreshCw size={13} />
                      )}
                    </Button>
                  </div>
                  {runs.length === 0 ? (
                    <p className="text-sm text-[var(--pc-text-muted)]">
                      No runs yet. Click <strong>Run Now</strong> or send a
                      webhook to start.
                    </p>
                  ) : (
                    <div className="flex flex-col gap-2 max-h-[540px] overflow-y-auto pr-0.5">
                      {runs.map((r) => {
                        const selected = selectedRunId === r.id;
                        return (
                          <button
                            key={r.id}
                            type="button"
                            onClick={() => {
                              setSelectedRunId(r.id);
                              setSelectedStepId(null);
                            }}
                            className={`w-full text-left rounded-lg border p-3 cursor-pointer transition flex flex-col gap-1 ${
                              selected
                                ? "border-[var(--pc-accent)] bg-[var(--pc-accent-soft)]/50"
                                : "border-[var(--pc-border)] bg-[var(--pc-surface)] hover:bg-[var(--pc-surface-subtle)]"
                            }`}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className={statusChipClass(r.status)}>
                                {humanStatus(r.status)}
                              </span>
                              <span className="text-[11px] text-[var(--pc-text-muted)]">
                                {r.trigger_kind}
                              </span>
                            </div>
                            <div className="text-xs font-semibold font-mono truncate text-[var(--pc-text)]">
                              {r.id}
                            </div>
                            <div className="text-[11px] text-[var(--pc-text-muted)]">
                              {fmtTime(r.created_at)}
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  )}
                </section>

                <section className="pc-card p-5 flex flex-col gap-4">
                  {!runDetail ? (
                    <p className="text-sm text-[var(--pc-text-muted)]">
                      Select a run to inspect every step’s input, output, and
                      logs.
                    </p>
                  ) : (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <h2 className="text-base font-semibold inline-flex items-center gap-1">
                            <span>
                              Run <code>{runDetail.run.id}</code>
                            </span>
                            <Help topic="replay" />
                          </h2>
                          <div className="flex items-center gap-2">
                            <span
                              className={statusChipClass(runDetail.run.status)}
                            >
                              {humanStatus(runDetail.run.status)}
                            </span>
                            {(runDetail.run.status === "failed" ||
                              runDetail.run.status === "needs_attention") && (
                              <Button
                                variant="secondary"
                                size="sm"
                                onClick={() => void copyRunPrompt(runDetail.run)}
                              >
                                {copiedPromptRunId === runDetail.run.id ? (
                                  <>
                                    <Check size={14} /> Copied
                                  </>
                                ) : (
                                  <>
                                    <Copy size={14} /> Copy prompt
                                  </>
                                )}
                              </Button>
                            )}
                          </div>
                        </div>
                        <p className="text-xs text-[var(--pc-text-muted)]">
                          Trigger: {runDetail.run.trigger_kind} (
                          {runDetail.run.trigger_id || "default"}) · Started{" "}
                          {fmtTime(runDetail.run.created_at)}
                        </p>
                      </div>

                      {runDetail.run.error && (
                        <div className="rounded-lg bg-[var(--pc-danger-soft)] text-[var(--pc-danger)] px-3.5 py-2.5 text-sm">
                          <strong>Error:</strong> {runDetail.run.error}
                        </div>
                      )}

                      <div className="flex flex-col gap-3">
                        {(runDetail.steps || []).map((sr) => {
                          const def = appInfo.workflow.steps.find(
                            (s) => s.id === sr.step_id,
                          );
                          const stepLogs = (runDetail.logs || []).filter(
                            (l) => l.step_id === sr.step_id,
                          );
                          const stepSubs = (runDetail.substeps || []).filter(
                            (ss) => ss.step_id === sr.step_id,
                          );
                          const matchingApproval = approvals.find(
                            (a) =>
                              a.run_id === runDetail.run.id &&
                              a.step_id === sr.step_id,
                          );
                          const isSelected = selectedStepId === sr.step_id;
                          return (
                            <div
                              key={sr.step_id}
                              className={`rounded-lg border p-3.5 transition flex flex-col gap-2.5 ${
                                isSelected
                                  ? "border-[var(--pc-accent)] bg-[var(--pc-accent-soft)]/30"
                                  : "border-[var(--pc-border)] bg-[var(--pc-surface)]"
                              }`}
                            >
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <strong className="text-sm">
                                  {def?.label || sr.step_id}
                                </strong>
                                <span className={statusChipClass(sr.status)}>
                                  {humanStatus(sr.status)}
                                </span>
                              </div>
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <span className="text-xs text-[var(--pc-text-muted)]">
                                  <code>{sr.step_id}</code> · attempt{" "}
                                  {sr.attempt}
                                </span>
                                {sr.status === "waiting_approval" &&
                                matchingApproval ? (
                                  <Button
                                    variant="primary"
                                    size="sm"
                                    onClick={() => {
                                      setFocusApprovalId(matchingApproval.id);
                                      selectTab("approvals");
                                    }}
                                  >
                                    Review approval <ArrowRight size={13} />
                                  </Button>
                                ) : (
                                  <Button
                                    variant="secondary"
                                    size="sm"
                                    onClick={() =>
                                      setReplayTarget({
                                        runId: runDetail.run.id,
                                        stepId: sr.step_id,
                                        input: JSON.stringify(
                                          sr.input ?? {},
                                          null,
                                          2,
                                        ),
                                      })
                                    }
                                  >
                                    <RotateCcw size={13} /> Retry from here
                                  </Button>
                                )}
                              </div>

                              {sr.error && (
                                <p className="text-xs text-[var(--pc-danger)]">
                                  {sr.error}
                                </p>
                              )}

                              <details
                                open={isSelected || sr.status === "failed"}
                              >
                                <summary className="cursor-pointer text-xs font-semibold text-[var(--pc-text-muted)] select-none">
                                  Input, Output &amp; Logs ({stepLogs.length})
                                </summary>
                                <div className="mt-2.5 space-y-2.5">
                                  <div>
                                    <div className="text-[11px] font-medium text-[var(--pc-text-muted)] mb-1">
                                      Input
                                    </div>
                                    <pre className="pc-code">
                                      {JSON.stringify(sr.input ?? {}, null, 2)}
                                    </pre>
                                  </div>
                                  {sr.output !== undefined &&
                                    sr.output !== null && (
                                      <div>
                                        <div className="text-[11px] font-medium text-[var(--pc-text-muted)] mb-1">
                                          Output
                                        </div>
                                        <pre className="pc-code">
                                          {JSON.stringify(sr.output, null, 2)}
                                        </pre>
                                      </div>
                                    )}
                                  {stepSubs.length > 0 && (
                                    <div>
                                      <div className="text-[11px] font-medium text-[var(--pc-text-muted)] mb-1">
                                        Checkpointed Sub-steps
                                      </div>
                                      <pre className="pc-code">
                                        {JSON.stringify(
                                          stepSubs.map((x) => ({
                                            key: x.key,
                                            status: x.status,
                                          })),
                                          null,
                                          2,
                                        )}
                                      </pre>
                                    </div>
                                  )}
                                  {stepLogs.length > 0 && (
                                    <div>
                                      <div className="text-[11px] font-medium text-[var(--pc-text-muted)] mb-1">
                                        Logs
                                      </div>
                                      <pre className="pc-code">
                                        {stepLogs
                                          .map(
                                            (l) =>
                                              `[${l.level.toUpperCase()}] ${l.message}`,
                                          )
                                          .join("\n")}
                                      </pre>
                                    </div>
                                  )}
                                </div>
                              </details>
                            </div>
                          );
                        })}
                      </div>
                    </>
                  )}
                </section>
              </div>
            </div>
          )}

          {/* TAB 2: SETUP */}
          {tab === "setup" && appInfo && (() => {
            const webhookSecretNames = new Set(
              appInfo.webhooks
                .map((w) => w.secret_name)
                .filter((name): name is string => Boolean(name)),
            );
            const connectionSecrets = appInfo.secrets.filter(
              (s) => !webhookSecretNames.has(s.name),
            );
            const connRequiredTotal = connectionSecrets.filter((s) => s.required).length;
            const connRequiredReady = connectionSecrets.filter(
              (s) => s.required && s.configured,
            ).length;
            const connConfiguredCount = connectionSecrets.filter((s) => s.configured).length;
            const hasTriggers = appInfo.webhooks.length > 0 || appInfo.crons.length > 0;
            const hasConnections = connectionSecrets.length > 0 || appInfo.oauth2.length > 0;

            return (
            <div className="flex flex-col gap-5">
              <PageExplainer id={helpIds.page("setup")} topic="setup" />

              {/* 1. Triggers (Webhooks with inline signing secret + Schedules) */}
              {hasTriggers && (
                <section className="pc-card p-5 space-y-4">
                  <div>
                    <h2 className="text-base font-semibold m-0 flex items-center gap-2">
                      <Webhook size={16} className="text-[var(--pc-accent)]" />
                      Triggers
                      <Help topic="triggers" />
                    </h2>
                    <p className="text-xs text-[var(--pc-text-muted)] mt-1 mb-0">
                      How external events and schedules start this workflow. Webhooks reject requests until their signing secret is set.
                    </p>
                  </div>

                  <div className="divide-y divide-[var(--pc-border)]">
                    {appInfo.webhooks.map((wh) => {
                      const whSecret = wh.secret_name
                        ? appInfo.secrets.find((s) => s.name === wh.secret_name)
                        : undefined;
                      const isProtected = Boolean(whSecret);
                      const isReady = !isProtected || Boolean(whSecret?.configured);
                      return (
                        <div
                          key={wh.id}
                          className="py-4 first:pt-1 last:pb-0 space-y-3"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-2">
                              <strong className="text-sm">{wh.label}</strong>
                              {isProtected && (
                                <span
                                  className={
                                    isReady
                                      ? "pc-chip pc-chip--success"
                                      : "pc-chip pc-chip--warn"
                                  }
                                >
                                  {isReady
                                    ? "Active · signed"
                                    : "Locked · set signing secret to enable"}
                                </span>
                              )}
                            </div>
                            <Button
                              variant="secondary"
                              size="sm"
                              onClick={() => {
                                void navigator.clipboard?.writeText(wh.url);
                                notify("Webhook URL copied");
                              }}
                            >
                              <Copy size={13} /> Copy URL
                            </Button>
                          </div>
                          {wh.description && (
                            <p className="text-xs text-[var(--pc-text-muted)] m-0">
                              {wh.description}
                            </p>
                          )}
                          <pre className="pc-code">{`POST ${wh.url}`}</pre>
                          {whSecret && (
                            <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] p-3.5">
                              {renderSecretControls(whSecret, {
                                allowGenerate: true,
                                helpTopic: "webhook-secret",
                              })}
                            </div>
                          )}
                        </div>
                      );
                    })}

                    {appInfo.crons.map((c) => (
                      <div
                        key={c.id}
                        className="py-4 first:pt-1 last:pb-0 space-y-2"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <strong className="text-sm inline-flex items-center gap-2">
                              <Clock size={15} className="text-[var(--pc-accent)]" />
                              {c.label}
                              <Help topic="schedules" />
                            </strong>
                            <span className="pc-chip pc-chip--muted">
                              <code>{c.expr}</code> ({c.timezone || "UTC"})
                            </span>
                          </div>
                          {c.drop_setup_url && (
                            <a
                              href={c.drop_setup_url}
                              target="_blank"
                              rel="noreferrer"
                              className="pc-btn pc-btn--secondary pc-btn--sm no-underline"
                            >
                              Configure in Drop <ExternalLink size={13} />
                            </a>
                          )}
                        </div>
                        {c.description && (
                          <p className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
                            {c.description}
                          </p>
                        )}
                        <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] px-3 py-2 text-xs text-[var(--pc-text-muted)] leading-relaxed">
                          <strong className="text-[var(--pc-text)]">
                            Platform capability ready:
                          </strong>{" "}
                          {c.drop_setup_url ? (
                            <>
                              Drop wakes this sleeping app on schedule via job{" "}
                              <code>{c.id}</code>. To pull data from a real
                              external source (API, inbox, or CRM), ask your AI
                              agent to implement the pull handler in code and
                              expose its settings and secrets here once your
                              data sources are defined.
                            </>
                          ) : (
                            <>
                              Runs locally on schedule (job{" "}
                              <code>{c.id}</code>). Implement your pull source
                              handler, settings, and secrets in code with your
                              AI agent once your data sources are defined.
                            </>
                          )}
                        </div>
                      </div>
                    ))}
                  </div>
                </section>
              )}

              {/* 2. External Connections (Outbound API Keys & OAuth2) */}
              {hasConnections && (
                <section className="pc-card p-5 space-y-4">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div>
                      <h2 className="text-base font-semibold m-0 flex items-center gap-2">
                        <KeyRound size={16} className="text-[var(--pc-accent)]" />
                        External Connections
                        <Help topic="connections" />
                      </h2>
                      <p className="text-xs text-[var(--pc-text-muted)] mt-1 mb-0">
                        Outbound API keys and accounts this workflow calls. Stored encrypted inside this app’s private volume (write-only).
                      </p>
                    </div>
                    {connRequiredTotal > 0 ? (
                      <span
                        className={
                          connRequiredReady >= connRequiredTotal
                            ? "pc-chip pc-chip--success"
                            : "pc-chip pc-chip--warn"
                        }
                      >
                        {connRequiredReady} / {connRequiredTotal} required ready
                      </span>
                    ) : connectionSecrets.length > 0 ? (
                      connConfiguredCount > 0 ? (
                        <span className="pc-chip pc-chip--success">
                          <Check size={12} /> {connConfiguredCount} /{" "}
                          {connectionSecrets.length} optional configured
                        </span>
                      ) : (
                        <span className="pc-chip pc-chip--muted">
                          All keys optional
                        </span>
                      )
                    ) : null}
                  </div>

                  {connectionSecrets.length > 0 && (
                    <div className="divide-y divide-[var(--pc-border)]">
                      {connectionSecrets.map((sec) => (
                        <div
                          key={sec.name}
                          className="py-4 first:pt-1 last:pb-0"
                        >
                          {renderSecretControls(sec)}
                        </div>
                      ))}
                    </div>
                  )}

                  {appInfo.oauth2.length > 0 && (
                    <div className="pt-4 border-t border-[var(--pc-border)] space-y-3">
                      <h3 className="text-sm font-semibold m-0">
                        OAuth2 Accounts
                      </h3>
                      {appInfo.oauth2.map((op) => (
                        <div
                          key={op.id}
                          className="rounded-lg border border-[var(--pc-border)] p-3.5 space-y-2"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex items-center gap-2">
                              <strong className="text-sm">{op.label}</strong>
                              <span
                                className={
                                  op.connected
                                    ? "pc-chip pc-chip--success"
                                    : "pc-chip pc-chip--muted"
                                }
                              >
                                {op.connected ? "Connected" : "Not connected"}
                              </span>
                            </div>
                            <div className="flex items-center gap-2">
                              <a
                                className="pc-btn pc-btn--primary pc-btn--sm no-underline"
                                href={`/auth/oauth/${op.id}/start`}
                              >
                                {op.connected ? "Reconnect" : "Connect"}
                              </a>
                              {op.connected && (
                                <Button
                                  variant="danger"
                                  size="sm"
                                  onClick={async () => {
                                    await api.disconnectOAuth(op.id);
                                    notify("Disconnected", op.label);
                                    await loadAll();
                                  }}
                                >
                                  Disconnect
                                </Button>
                              )}
                            </div>
                          </div>
                          <p className="text-xs text-[var(--pc-text-muted)] m-0">
                            Callback URL: <code>{op.callback_url}</code>
                          </p>
                        </div>
                      ))}
                    </div>
                  )}
                </section>
              )}

              {/* 3. Workflow Settings */}

              {appInfo.settings.length > 0 && (() => {
                const isSettingDirty = (st: (typeof appInfo.settings)[number]) =>
                  st.kind !== "bool" &&
                  JSON.stringify(settingDrafts[st.name] ?? st.value) !==
                    JSON.stringify(st.value);
                const dirtyFields = appInfo.settings.filter(isSettingDirty);
                const hasDirty = dirtyFields.length > 0;
                const saveDirtySettings = async () => {
                  setSavingSettings(true);
                  try {
                    const patch: Record<string, unknown> = {};
                    for (const st of dirtyFields) {
                      patch[st.name] = settingDrafts[st.name];
                    }
                    const res = await api.saveSettings(patch);
                    setAppInfo((prev) =>
                      prev ? { ...prev, settings: res.settings } : prev,
                    );
                    const synced: Record<string, unknown> = {};
                    for (const s of res.settings) synced[s.name] = s.value;
                    setSettingDrafts(synced);
                    notify("Settings saved");
                  } catch (e) {
                    notify("Failed to save settings", (e as Error).message);
                  } finally {
                    setSavingSettings(false);
                  }
                };
                const discardDirtySettings = () => {
                  const reset: Record<string, unknown> = {};
                  for (const s of appInfo.settings) reset[s.name] = s.value;
                  setSettingDrafts(reset);
                };
                return (
                <section className="pc-card p-5 space-y-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <h2 className="text-base font-semibold m-0 inline-flex items-center">
                        Workflow Settings
                        <Help topic="settings" />
                      </h2>
                      <p className="text-xs text-[var(--pc-text-muted)] mt-1 mb-0">
                        Toggles apply immediately. Text and numeric changes save when you click Save changes below.
                      </p>
                    </div>
                    <div className="shrink-0 h-7 flex items-center">
                      {hasDirty ? (
                        <span className="pc-chip pc-chip--warn">
                          Unsaved changes
                        </span>
                      ) : (
                        <span className="pc-chip pc-chip--success">
                          <Check size={12} /> All saved
                        </span>
                      )}
                    </div>
                  </div>

                  <div className="divide-y divide-[var(--pc-border)]">
                    {appInfo.settings.map((st) => {
                      const dirty = isSettingDirty(st);
                      return (
                      <div
                        key={st.name}
                        className="py-4 first:pt-1 last:pb-0 space-y-2"
                      >
                        <div className="flex items-center justify-between gap-4">
                          <div className="space-y-0.5 min-w-0">
                            <div className="flex items-center gap-2 min-h-6">
                              <label className="text-sm font-medium block">
                                {st.label}
                              </label>
                              {dirty && (
                                <span className="pc-chip pc-chip--warn">
                                  Unsaved
                                </span>
                              )}
                            </div>
                            {st.description && (
                              <p className="text-xs text-[var(--pc-text-muted)] m-0">
                                {st.description}
                              </p>
                            )}
                          </div>
                          {st.kind === "bool" && (
                            <div className="flex items-center gap-2.5 shrink-0">
                              <span className="text-xs text-[var(--pc-text-muted)]">
                                {savingBoolName === st.name
                                  ? "Saving…"
                                  : Boolean(settingDrafts[st.name])
                                    ? "On"
                                    : "Off"}
                              </span>
                              <Switch
                                checked={Boolean(settingDrafts[st.name])}
                                disabled={savingBoolName === st.name}
                                aria-label={st.label}
                                onCheckedChange={async (checked) => {
                                  const prevVal = Boolean(settingDrafts[st.name]);
                                  setSettingDrafts((prev) => ({
                                    ...prev,
                                    [st.name]: checked,
                                  }));
                                  setSavingBoolName(st.name);
                                  try {
                                    const res = await api.saveSettings({
                                      [st.name]: checked,
                                    });
                                    setAppInfo((prev) =>
                                      prev ? { ...prev, settings: res.settings } : prev,
                                    );
                                    notify(
                                      st.label,
                                      checked ? "Enabled and saved." : "Disabled and saved.",
                                    );
                                  } catch (e) {
                                    setSettingDrafts((prev) => ({
                                      ...prev,
                                      [st.name]: prevVal,
                                    }));
                                    notify(
                                      "Could not update setting",
                                      (e as Error).message,
                                    );
                                  } finally {
                                    setSavingBoolName(null);
                                  }
                                }}
                              />
                            </div>
                          )}
                        </div>
                        {st.kind === "textarea" && (
                          <textarea
                            rows={3}
                            className="pc-textarea"
                            value={String(settingDrafts[st.name] ?? "")}
                            onChange={(e) =>
                              setSettingDrafts({
                                ...settingDrafts,
                                [st.name]: e.target.value,
                              })
                            }
                          />
                        )}
                        {st.kind === "number" && (
                          <input
                            type="number"
                            className="pc-input max-w-[200px]"
                            value={Number(settingDrafts[st.name] ?? 0)}
                            onChange={(e) =>
                              setSettingDrafts({
                                ...settingDrafts,
                                [st.name]: Number(e.target.value),
                              })
                            }
                          />
                        )}
                        {st.kind === "select" && st.options && (
                          <select
                            className="pc-select max-w-xs"
                            value={String(settingDrafts[st.name] ?? "")}
                            onChange={(e) =>
                              setSettingDrafts({
                                ...settingDrafts,
                                [st.name]: e.target.value,
                              })
                            }
                          >
                            {st.options.map((opt) => (
                              <option key={opt} value={opt}>
                                {opt}
                              </option>
                            ))}
                          </select>
                        )}
                        {st.kind === "text" && (
                          <input
                            type="text"
                            className="pc-input max-w-md"
                            value={String(settingDrafts[st.name] ?? "")}
                            onChange={(e) =>
                              setSettingDrafts({
                                ...settingDrafts,
                                [st.name]: e.target.value,
                              })
                            }
                          />
                        )}
                      </div>
                      );
                    })}
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-3 pt-3 border-t border-[var(--pc-border)]">
                    <span className="text-xs text-[var(--pc-text-muted)]">
                      {hasDirty
                        ? `${dirtyFields.length} ${dirtyFields.length === 1 ? "setting has" : "settings have"} unsaved changes.`
                        : "All text and numeric settings are up to date."}
                    </span>
                    <div className="flex items-center gap-2">
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={!hasDirty || savingSettings}
                        onClick={discardDirtySettings}
                      >
                        Discard
                      </Button>
                      <Button
                        variant="primary"
                        size="sm"
                        disabled={!hasDirty || savingSettings}
                        onClick={() => void saveDirtySettings()}
                      >
                        <Check size={14} />{" "}
                        {savingSettings ? "Saving…" : "Save changes"}
                      </Button>
                    </div>
                  </div>
                </section>
                );
              })()}

            </div>
            );
          })()}

          {/* TAB 3: FIX WITH AI */}
          {tab === "fix" && appInfo && (
            <div className="flex flex-col gap-5">
              <PageExplainer id={helpIds.page("fix")} topic="fix" />

              <section className="pc-card p-5 flex flex-col gap-4">
                <div>
                  <h2 className="text-base font-semibold flex items-center gap-2">
                    <Sparkles size={16} className="text-[var(--pc-accent)]" />
                    Fix Failed Runs
                    <Help topic="error-bundle" />
                  </h2>
                  <p className="text-xs text-[var(--pc-text-muted)] mt-1">
                    Copy a ready-to-paste investigation prompt for any failed or
                    paused run — with Flow &amp; Drop MCP tool hints and
                    secret-redacted error context.
                  </p>
                </div>

                {failingRuns.length === 0 ? (
                  <p className="text-sm text-[var(--pc-text-muted)] m-0">
                    Everything looks healthy — no failed runs right now.
                  </p>
                ) : (
                  <div className="divide-y divide-[var(--pc-border)]">
                    {failingRuns.map((r) => (
                      <div
                        key={r.id}
                        className="py-3.5 first:pt-0 last:pb-0 space-y-2"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className={statusChipClass(r.status)}>
                              {humanStatus(r.status)}
                            </span>
                            <code className="text-xs font-semibold">
                              {r.id}
                            </code>
                            <span className="text-xs text-[var(--pc-text-muted)]">
                              step: {r.current_step_id}
                            </span>
                          </div>
                          <Button
                            variant="primary"
                            size="sm"
                            aria-label={`Copy prompt for ${r.id}`}
                            onClick={() => void copyRunPrompt(r)}
                          >
                            {copiedPromptRunId === r.id ? (
                              <>
                                <Check size={13} /> Copied
                              </>
                            ) : (
                              <>
                                <Copy size={13} /> Copy prompt
                              </>
                            )}
                          </Button>
                        </div>
                        {r.error && (
                          <p className="text-xs text-[var(--pc-danger)] m-0">
                            {r.error}
                          </p>
                        )}
                      </div>
                    ))}
                  </div>
                )}

                {aiPromptText && (
                  <div className="space-y-2 pt-2">
                    <div className="flex items-center justify-between gap-2">
                      <strong className="text-xs">
                        Agent Investigation Prompt (Secrets Redacted)
                      </strong>
                      <div className="flex items-center gap-1.5">
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => {
                            void navigator.clipboard?.writeText(aiPromptText);
                            notify("Prompt copied");
                          }}
                        >
                          <Copy size={13} /> Copy prompt
                        </Button>
                        {aiBundleText && (
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => {
                              void navigator.clipboard?.writeText(aiBundleText);
                              notify("Copied raw JSON");
                            }}
                          >
                            <Copy size={13} /> Raw JSON
                          </Button>
                        )}
                      </div>
                    </div>
                    <pre className="pc-code max-h-80 whitespace-pre-wrap">
                      {aiPromptText}
                    </pre>
                  </div>
                )}
              </section>

              {/* 1. Connect an assistant (Crew / Drop-style OAuth 2.1 + Drop SSO) */}
              <section className="pc-card p-5 flex flex-col gap-4">
                <div className="min-w-0">
                  <h2 className="text-base font-semibold flex items-center gap-2">
                    <Terminal size={16} className="text-[var(--pc-accent)]" />
                    Connect an assistant
                    <Help topic="mcp" />
                  </h2>
                  <p className="text-xs text-[var(--pc-text-muted)] mt-1">
                    Connect Claude, ChatGPT, Antigravity, or Codex using the
                    same OAuth 2.1 + Drop Single Sign-On flow as Crew, Atlas,
                    Forms, and Sites — no static API tokens to copy or manage.
                  </p>
                </div>

                <ol className="flex flex-col gap-3 p-0 list-none">
                  <li className="rounded-xl border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] p-3.5 flex flex-col gap-2">
                    <div className="flex items-center gap-2">
                      <span className="w-5 h-5 rounded-full bg-[var(--pc-accent-soft)] text-[var(--pc-accent)] text-[11px] font-bold grid place-items-center shrink-0">
                        1
                      </span>
                      <strong className="text-sm text-[var(--pc-text)]">
                        Add this MCP address to your assistant
                      </strong>
                    </div>
                    <p className="text-xs text-[var(--pc-text-muted)]">
                      Paste this URL wherever your assistant asks for a remote
                      MCP server.
                    </p>
                    <div className="flex flex-wrap items-center gap-2">
                      <code className="flex-1 min-w-[200px] rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface)] px-3 py-2 text-xs text-[var(--pc-text)] break-all">
                        {`${appInfo.origin}/mcp`}
                      </code>
                      <Button
                        variant="primary"
                        size="sm"
                        onClick={() => {
                          void navigator.clipboard?.writeText(
                            `${appInfo.origin}/mcp`,
                          );
                          setMcpCopied(true);
                          notify("MCP address copied");
                          window.setTimeout(() => setMcpCopied(false), 1800);
                        }}
                      >
                        {mcpCopied ? (
                          <>
                            <Check size={13} /> Copied
                          </>
                        ) : (
                          <>
                            <Copy size={13} /> Copy MCP address
                          </>
                        )}
                      </Button>
                    </div>
                  </li>

                  <li className="rounded-xl border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] p-3.5 flex flex-col gap-1">
                    <div className="flex items-center gap-2">
                      <span className="w-5 h-5 rounded-full bg-[var(--pc-accent-soft)] text-[var(--pc-accent)] text-[11px] font-bold grid place-items-center shrink-0">
                        2
                      </span>
                      <strong className="text-sm text-[var(--pc-text)]">
                        Approve the connection with Drop SSO
                      </strong>
                    </div>
                    <p className="text-xs text-[var(--pc-text-muted)]">
                      Your assistant will open this app in your browser. Sign in
                      with Drop (if not already signed in) and click{" "}
                      <strong className="text-[var(--pc-text)]">
                        Allow access
                      </strong>
                      .
                    </p>
                  </li>

                  <li className="rounded-xl border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] p-3.5 flex flex-col gap-1">
                    <div className="flex items-center gap-2">
                      <span className="w-5 h-5 rounded-full bg-[var(--pc-accent-soft)] text-[var(--pc-accent)] text-[11px] font-bold grid place-items-center shrink-0">
                        3
                      </span>
                      <strong className="text-sm text-[var(--pc-text)]">
                        Operate or debug directly from chat
                      </strong>
                    </div>
                    <p className="text-xs text-[var(--pc-text-muted)]">
                      Go back to your assistant and ask, “Show me the pending
                      approvals and recent runs in {appInfo.name}” or “Update
                      the score threshold to 70”.
                    </p>
                  </li>
                </ol>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-xs text-[var(--pc-text-muted)]">
                  <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] px-3 py-2">
                    <strong className="text-[var(--pc-text)] block mb-0.5">
                      Inspect &amp; Debug
                    </strong>
                    <code>flow_overview</code>, <code>flow_list_runs</code>,{" "}
                    <code>flow_get_run</code>, <code>flow_error_bundle</code>
                  </div>
                  <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] px-3 py-2">
                    <strong className="text-[var(--pc-text)] block mb-0.5">
                      Run &amp; Replay
                    </strong>
                    <code>flow_start_run</code>, <code>flow_replay_run</code>,{" "}
                    <code>flow_cancel_run</code>
                  </div>
                  <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] px-3 py-2">
                    <strong className="text-[var(--pc-text)] block mb-0.5">
                      Manual Approvals
                    </strong>
                    <code>flow_list_approvals</code>,{" "}
                    <code>flow_decide_approval</code>
                  </div>
                  <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-bg)] px-3 py-2">
                    <strong className="text-[var(--pc-text)] block mb-0.5">
                      Live Setup (Write-Only Secrets)
                    </strong>
                    <code>flow_update_settings</code>,{" "}
                    <code>flow_set_secret</code>, <code>flow_test_secret</code>,{" "}
                    <code>flow_delete_secret</code>,{" "}
                    <code>flow_disconnect_oauth</code>
                  </div>
                </div>

                {/* Connected assistants list with per-client Disconnect */}
                <div className="pt-3 border-t border-[var(--pc-border)] flex flex-col gap-2.5">
                  <h3 className="text-sm font-semibold text-[var(--pc-text)]">
                    Connected assistants ({mcpConnections.length})
                  </h3>
                  {mcpConnections.length === 0 ? (
                    <p className="text-xs text-[var(--pc-text-muted)]">
                      No assistants connected yet. Paste the MCP address above
                      into Claude, ChatGPT, Antigravity, or Codex to connect.
                    </p>
                  ) : (
                    <ul className="divide-y divide-[var(--pc-border)] rounded-lg border border-[var(--pc-border)] p-0 list-none overflow-hidden">
                      {mcpConnections.map((conn) => (
                        <li
                          key={conn.id}
                          className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 bg-[var(--pc-surface)]"
                        >
                          <div className="flex flex-col gap-0.5 min-w-0">
                            <span className="text-sm font-medium text-[var(--pc-text)] truncate">
                              {conn.name}
                            </span>
                            <span className="text-xs text-[var(--pc-text-muted)]">
                              Connected{" "}
                              {new Date(conn.created * 1000).toLocaleDateString(
                                undefined,
                                { dateStyle: "medium" },
                              )}
                            </span>
                          </div>
                          <Button
                            variant="secondary"
                            size="sm"
                            disabled={revokingConnId === conn.id}
                            onClick={async () => {
                              if (
                                !window.confirm(
                                  `Disconnect ${conn.name}? It loses access immediately.`,
                                )
                              ) {
                                return;
                              }
                              setRevokingConnId(conn.id);
                              try {
                                await api.revokeMCPConnection(conn.id);
                                notify("Assistant disconnected", conn.name);
                                await loadAll();
                              } catch (e) {
                                notify(
                                  "Could not disconnect",
                                  (e as Error).message,
                                );
                              } finally {
                                setRevokingConnId(null);
                              }
                            }}
                          >
                            Disconnect
                          </Button>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </section>
            </div>
          )}

          {/* TAB 4: GUIDE */}
          {tab === "guide" && appInfo && (
            <Guide
              appName={appInfo.name}
              focusTopic={guideTopic}
              onNavigateTab={(next) => selectTab(next)}
            />
          )}
        </main>
      </div>

      {/* Run Now Dialog (@ui-sdk/react) */}
      <Dialog open={showRunModal} onOpenChange={setShowRunModal}>
        <DialogBackdrop className="pc-dialog-backdrop" />
        <DialogContent className="pc-dialog-content space-y-4">
          <div className="flex items-start justify-between gap-3">
            <div>
              <DialogTitle className="text-lg font-semibold m-0">
                {appInfo?.manual?.label || "Run Workflow Now"}
              </DialogTitle>
              <DialogDescription className="text-sm text-[var(--pc-text-muted)] mt-1 mb-0">
                {appInfo?.manual?.description ||
                  "Provide JSON input for a test or manual run."}
              </DialogDescription>
            </div>
            <DialogClose className="pc-btn pc-btn--ghost pc-btn--icon">
              <X size={16} />
            </DialogClose>
          </div>
          {appInfo?.manual?.examples && appInfo.manual.examples.length > 0 && (
            <div className="space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                {appInfo.manual.examples.map((ex, idx) => {
                  const active =
                    selectedPreset === idx && manualInput === ex.input_json;
                  return (
                    <Button
                      key={ex.label}
                      variant={active ? "primary" : "secondary"}
                      size="sm"
                      onClick={() => {
                        setSelectedPreset(idx);
                        setManualInput(ex.input_json);
                      }}
                    >
                      {ex.label}
                    </Button>
                  );
                })}
              </div>
              {appInfo.manual.examples[selectedPreset]?.description && (
                <p className="text-xs text-[var(--pc-text-muted)] m-0">
                  {appInfo.manual.examples[selectedPreset].description}
                </p>
              )}
            </div>
          )}
          <textarea
            rows={7}
            className="pc-textarea font-mono text-xs"
            value={manualInput}
            onChange={(e) => setManualInput(e.target.value)}
          />
          <div className="flex items-center justify-end gap-2">
            <Button
              variant="secondary"
              onClick={() => setShowRunModal(false)}
            >
              Cancel
            </Button>
            <Button
              variant="primary"
              onClick={async () => {
                try {
                  const parsed = JSON.parse(manualInput || "{}");
                  const res = await api.startRun(parsed);
                  setShowRunModal(false);
                  setSelectedRunId(res.run.id);
                  setTab("activity");
                  notify("Run started", res.run.id);
                  await loadAll();
                } catch (e) {
                  notify("Could not start run", (e as Error).message);
                }
              }}
            >
              <Play size={14} /> Start Run
            </Button>
          </div>
        </DialogContent>
      </Dialog>

      {/* Partial Replay Dialog (@ui-sdk/react) */}
      <Dialog
        open={Boolean(replayTarget)}
        onOpenChange={(open) => {
          if (!open) setReplayTarget(null);
        }}
      >
        <DialogBackdrop className="pc-dialog-backdrop" />
        <DialogContent className="pc-dialog-content space-y-4">
          <div className="flex items-start justify-between gap-3">
            <div>
              <DialogTitle className="text-lg font-semibold m-0">
                Retry from step “{replayTarget?.stepId}”
              </DialogTitle>
              <DialogDescription className="text-sm text-[var(--pc-text-muted)] mt-1 mb-0">
                Earlier completed steps will be reused (no duplicate actions).
                You can optionally adjust this step’s input JSON.
              </DialogDescription>
            </div>
            <DialogClose className="pc-btn pc-btn--ghost pc-btn--icon">
              <X size={16} />
            </DialogClose>
          </div>
          <textarea
            rows={7}
            className="pc-textarea font-mono text-xs"
            value={replayTarget?.input || "{}"}
            onChange={(e) =>
              replayTarget &&
              setReplayTarget({ ...replayTarget, input: e.target.value })
            }
          />
          <div className="flex items-center justify-end gap-2">
            <Button variant="secondary" onClick={() => setReplayTarget(null)}>
              Cancel
            </Button>
            <Button
              variant="primary"
              onClick={async () => {
                if (!replayTarget) return;
                try {
                  const parsed = JSON.parse(replayTarget.input || "{}");
                  const res = await api.replayRun(
                    replayTarget.runId,
                    replayTarget.stepId,
                    parsed,
                  );
                  setReplayTarget(null);
                  setSelectedRunId(res.run.id);
                  notify("Replaying run", res.run.id);
                  await loadAll();
                } catch (e) {
                  notify("Could not replay run", (e as Error).message);
                }
              }}
            >
              <RotateCcw size={14} /> Retry from this step
            </Button>
          </div>
        </DialogContent>
      </Dialog>

      <AppToastRegion />
    </div>
    </HelpGuideProvider>
  );
}
