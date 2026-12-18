export interface StepDef {
  id: string;
  label: string;
  description?: string;
  side_effect: boolean;
  max_attempts: number;
}

export interface EdgeDef {
  from: string;
  to: string;
  label?: string;
  conditional?: boolean;
}

export interface WorkflowDef {
  id: string;
  title: string;
  description?: string;
  entry_step_id: string;
  steps: StepDef[];
  edges: EdgeDef[];
}

export interface SecretView {
  name: string;
  label: string;
  description?: string;
  placeholder?: string;
  required: boolean;
  help_url?: string;
  has_test: boolean;
  configured: boolean;
  hint?: string;
  updated_at?: string;
}

export interface SettingView {
  name: string;
  label: string;
  description?: string;
  kind: 'text' | 'textarea' | 'number' | 'bool' | 'select';
  default: unknown;
  value: unknown;
  options?: string[];
}

export interface OAuthView {
  id: string;
  label: string;
  description?: string;
  scopes: string[];
  connected: boolean;
  expires_at?: string;
  callback_url: string;
}

export interface WebhookView {
  id: string;
  path: string;
  url: string;
  label: string;
  description?: string;
  secret_name?: string;
  example_json?: string;
}

export interface CronView {
  id: string;
  expr: string;
  timezone?: string;
  label: string;
  description?: string;
  drop_setup_url?: string;
}

export interface AppInfo {
  name: string;
  slug: string;
  version: string;
  description?: string;
  local: boolean;
  origin: string;
  owner_email: string;
  manage_url?: string;
  support_url?: string;
  drop_schedules_url?: string;
  graph_version: string;
  workflow: WorkflowDef;
  manual?: {
    label: string;
    description?: string;
    example_json?: string;
    examples?: { label: string; description?: string; input_json: string }[];
  };
  webhooks: WebhookView[];
  crons: CronView[];
  secrets: SecretView[];
  oauth2: OAuthView[];
  settings: SettingView[];
  setup_summary: {
    required_total: number;
    required_ready: number;
    complete: boolean;
  };
}

export interface RunRecord {
  id: string;
  workflow_id: string;
  graph_version: string;
  trigger_kind: string;
  trigger_id?: string;
  status: string;
  input?: unknown;
  output?: unknown;
  error?: string;
  current_step_id?: string;
  parent_run_id?: string;
  forked_from_step?: string;
  created_at: string;
  updated_at: string;
  finished_at?: string;
}

export interface StepRunRecord {
  id: number;
  run_id: string;
  step_id: string;
  status: string;
  attempt: number;
  input?: unknown;
  output?: unknown;
  error?: string;
  started_at: string;
  finished_at?: string;
}

export interface SubStepRecord {
  run_id: string;
  step_id: string;
  key: string;
  status: string;
  output?: unknown;
  updated_at: string;
}

export interface LogRecord {
  id: number;
  run_id: string;
  step_id: string;
  level: string;
  message: string;
  fields?: unknown;
  created_at: string;
}

export interface ApprovalRecord {
  id: string;
  run_id: string;
  step_id: string;
  key: string;
  title: string;
  description?: string;
  summary?: unknown;
  approve_text: string;
  reject_text: string;
  status: 'pending' | 'approved' | 'rejected';
  decision?: { approved: boolean; comment?: string; decided_by?: string; decided_at: string };
  created_at: string;
  decided_at?: string;
}

export interface RunDetail {
  run: RunRecord;
  steps: StepRunRecord[];
  substeps: SubStepRecord[];
  logs: LogRecord[];
  approvals: ApprovalRecord[];
}
