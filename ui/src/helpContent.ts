export type HelpPageTopic = "activity" | "approvals" | "setup" | "fix";

export type HelpGlossaryTopic =
  | "get-started"
  | "workflow-map"
  | "run-now"
  | "runs"
  | "replay"
  | "manual-review"
  | "triggers"
  | "webhook-secret"
  | "schedules"
  | "connections"
  | "settings"
  | "error-bundle"
  | "mcp";

export type HelpTopic = HelpPageTopic | HelpGlossaryTopic;

export interface HelpEntry {
  name: string;
  question: string;
  what: string;
  action: string;
}

export const pageTopics: readonly HelpPageTopic[] = [
  "activity",
  "approvals",
  "setup",
  "fix",
];

export const glossaryTopics: readonly HelpGlossaryTopic[] = [
  "get-started",
  "workflow-map",
  "run-now",
  "runs",
  "replay",
  "manual-review",
  "triggers",
  "webhook-secret",
  "schedules",
  "connections",
  "settings",
  "error-bundle",
  "mcp",
];

export function guideAnchor(topic: HelpTopic): string {
  return `flow-guide-${topic}`;
}

export const helpContent: Record<HelpTopic, HelpEntry> = {
  activity: {
    name: "Activity",
    question: "What is the Activity page?",
    what: "Activity is your live dashboard for this automation. It shows the Workflow Map and every run that has happened — whether triggered manually, by a webhook, or on a schedule.",
    action:
      "Click any run on the left to inspect its steps, inputs, outputs, and logs. Click Run Now at the top right to test with a sample payload.",
  },
  approvals: {
    name: "Approvals",
    question: "What is the Approvals queue?",
    what: "Approvals holds runs that paused on purpose so a human can check the result before an external action (like emailing a lead or syncing to a CRM) takes place.",
    action:
      "Review items one by one with auto-advance, or filter and check multiple rows to approve or reject a large backlog in bulk.",
  },
  setup: {
    name: "Setup",
    question: "What is the Setup page?",
    what: "Setup is where you connect this automation to the outside world and tune its live behavior — without editing code or redeploying.",
    action:
      "Configure incoming triggers (webhooks and Drop schedules), store write-only API keys under External Connections, and adjust Workflow Settings anytime.",
  },
  fix: {
    name: "AI & MCP",
    question: "What is the AI & MCP page?",
    what: "AI & MCP lets you connect your AI assistant (Claude, ChatGPT, Antigravity, Codex) with OAuth 2.1 + Drop Single Sign-On, or copy ready-to-paste AI investigation prompts for failed runs.",
    action:
      "Copy a prompt for any failed run (with MCP tool hints and secret-redacted context) or connect your assistant via the MCP address below.",
  },
  "get-started": {
    name: "Getting started",
    question: "How does this checklist work?",
    what: "This quick checklist tracks your first steps with this automation so you can see how triggers, approvals, and settings fit together.",
    action:
      "Tick “Don’t show this again” once you’re comfortable. You can bring all tips back anytime from the Guide page.",
  },
  "workflow-map": {
    name: "Workflow Map",
    question: "How do I read the Workflow Map?",
    what: "The map shows every step compiled into this automation and how data branches between them (for example, High Value vs Standard paths).",
    action:
      "Node colors reflect the selected run: green is completed, calm blue is waiting for your review, and red means an error. Click any node to jump straight to its logs.",
  },
  "run-now": {
    name: "Run Now",
    question: "What does Run Now do?",
    what: "Run Now starts a real execution of this automation immediately using sample or custom JSON input, without needing an external webhook.",
    action:
      "Pick a preset (like High-Value vs Standard) to see how different inputs travel through the Workflow Map.",
  },
  runs: {
    name: "Recent Runs",
    question: "What are Runs?",
    what: "Each run is one complete execution of the workflow, recorded durably in this app’s private SQLite database with every step’s input, output, and logs.",
    action:
      "Select any run to highlight its path on the Workflow Map and inspect each step in detail on the right.",
  },
  replay: {
    name: "Retry from here (Partial Replay)",
    question: "What does Retry from here do?",
    what: "Partial Replay starts a new run from a specific step while reusing the saved outputs of earlier completed steps — so earlier side effects are never duplicated.",
    action:
      "Use it after fixing a setting or tweaking a step’s input JSON to test or recover cleanly from that exact point.",
  },
  "manual-review": {
    name: "Manual review (Human-in-the-loop)",
    question: "Why is this run paused for review?",
    what: "This isn’t an error — the workflow paused intentionally at an approval step so you can verify the drafted output before syncing or sending anything externally.",
    action:
      "Add an optional note and click Approve to resume the workflow right where it paused, or Reject to stop that branch cleanly.",
  },
  triggers: {
    name: "Triggers",
    question: "What are Triggers?",
    what: "Triggers define how external events start this workflow automatically: incoming Webhooks (push) and recurring Schedules (wake-up).",
    action:
      "Copy a webhook URL into your form or service (after setting its signing secret), or click Configure in Drop to manage recurring schedules.",
  },
  "webhook-secret": {
    name: "Webhook Signing Secret",
    question: "Why does a webhook need a signing secret?",
    what: "The signing secret is a shared password used to verify the X-PocketContext-Signature (or X-Flow-Signature) HMAC-SHA256 header on incoming webhook requests from PocketContext Sites, Forms, or custom senders so strangers on the internet cannot trigger your workflow.",
    action:
      "Click Generate to create a strong secret automatically (it copies to your clipboard once) and paste the same secret into your webhook sender.",
  },
  schedules: {
    name: "Schedules (Drop Wake-Up & Pull)",
    question: "How do scheduled wake-ups and pull sources work?",
    what: "Drop can wake this sleeping app on any cron schedule so your workflow can periodically pull new data from external sources (APIs, CRMs, inboxes, or feeds) without staying awake 24/7.",
    action:
      "Click Configure in Drop to manage the schedule timing. To pull from a real source, implement the fetch logic (and any needed settings or API secrets) in code with your AI agent once your data sources are defined.",
  },
  connections: {
    name: "External Connections",
    question: "How are API keys stored here?",
    what: "External Connections hold outbound API keys and OAuth2 accounts this workflow calls (like a CRM or email API). Secrets are encrypted with AES-256-GCM inside your private volume.",
    action:
      "Secrets are write-only: once saved, neither the browser, logs, AI bundles, nor backups can read them back. Optional keys can be left blank to run safely in simulated mode.",
  },
  settings: {
    name: "Workflow Settings",
    question: "How do Workflow Settings work?",
    what: "Settings let you tune thresholds, toggles, prompts, delays, and destination URLs live — without editing code or deploying a new release.",
    action:
      "On/off switches save immediately. For numbers and text fields, click Save changes at the bottom of the card when you’re done.",
  },
  "error-bundle": {
    name: "AI Investigation Prompt (Secrets Redacted)",
    question: "What is inside the copied prompt?",
    what: "The prompt gives your AI agent everything it needs to diagnose a failed run: Flow and Drop MCP tool hints (so an already-connected assistant can inspect live state), the failing step, input payload, error message, logs, and graph version — with all secret values automatically scrubbed.",
    action:
      "Click Copy prompt and paste it straight into Antigravity, Claude, ChatGPT, or Codex to diagnose the root cause, write a local regression test, and recover cleanly.",
  },
  mcp: {
    name: "Connect an assistant (OAuth 2.1 MCP)",
    question: "How do I connect my AI assistant via MCP?",
    what: "This app’s /mcp endpoint uses standard OAuth 2.1 + Drop Single Sign-On — just like Crew, Atlas, Forms, and Sites — and exposes 100% of what you can do in the UI (inspect runs, Run Now, replay, approvals, settings, and write-only secrets).",
    action:
      "Copy the MCP address into your assistant, approve access in the browser, and manage or disconnect assistants anytime under Connected assistants.",
  },
};
