async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  });
  const text = await res.text();
  let data: unknown = {};
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }
  if (!res.ok) {
    const msg = (data as { error?: string })?.error || `Request failed (${res.status})`;
    throw new Error(msg);
  }
  return data as T;
}

export interface AuthState {
  authenticated: boolean;
  local: boolean;
  email: string;
  owner_hint: string;
  app_name?: string;
  sso_enabled?: boolean;
  sso_path?: string;
}

export const api = {
  authState: () => req<AuthState>('/auth/state'),
  sendCode: () => req<{ ok: boolean; owner_hint: string }>('/auth/send', { method: 'POST', body: '{}' }),
  verifyCode: (code: string) => req<{ ok: boolean; email: string }>('/auth/verify', { method: 'POST', body: JSON.stringify({ code }) }),
  completeDropSSO: (code: string, state: string, path = '/api/drop/sign-in') =>
    req<{ ok: boolean; email: string }>(path, { method: 'POST', body: JSON.stringify({ code, state }) }),
  logout: () => req<{ ok: boolean }>('/auth/logout', { method: 'POST', body: '{}' }),

  getApp: () => req<import('./types').AppInfo>('/api/v1/app'),
  listRuns: (status?: string) => req<{ runs: import('./types').RunRecord[] }>(`/api/v1/runs${status ? `?status=${encodeURIComponent(status)}` : ''}`),
  getRun: (id: string) => req<import('./types').RunDetail>(`/api/v1/runs/${encodeURIComponent(id)}`),
  startRun: (input: unknown) => req<{ run: import('./types').RunRecord }>('/api/v1/runs', { method: 'POST', body: JSON.stringify({ input }) }),
  replayRun: (id: string, stepId: string, overrideInput?: unknown) =>
    req<{ run: import('./types').RunRecord }>(`/api/v1/runs/${encodeURIComponent(id)}/replay`, {
      method: 'POST',
      body: JSON.stringify({ step_id: stepId, override_input: overrideInput }),
    }),
  cancelRun: (id: string) => req<{ ok: boolean }>(`/api/v1/runs/${encodeURIComponent(id)}/cancel`, { method: 'POST', body: '{}' }),
  getAIBundle: (id: string) => req<Record<string, unknown>>(`/api/v1/runs/${encodeURIComponent(id)}/ai-bundle`),

  listApprovals: (status = 'pending') => req<{ approvals: import('./types').ApprovalRecord[] }>(`/api/v1/approvals?status=${encodeURIComponent(status)}`),
  decideApproval: (id: string, approved: boolean, comment: string) =>
    req<{ approval: import('./types').ApprovalRecord }>(`/api/v1/approvals/${encodeURIComponent(id)}/decide`, {
      method: 'POST',
      body: JSON.stringify({ approved, comment }),
    }),

  saveSecret: (name: string, value: string) =>
    req<{ ok: boolean; hint: string }>(`/api/v1/secrets/${encodeURIComponent(name)}`, {
      method: 'PUT',
      body: JSON.stringify({ value }),
    }),
  deleteSecret: (name: string) =>
    req<{ ok: boolean }>(`/api/v1/secrets/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  testSecret: (name: string) =>
    req<{ ok: boolean; message?: string; error?: string }>(`/api/v1/secrets/${encodeURIComponent(name)}/test`, {
      method: 'POST',
      body: '{}',
    }),

  saveSettings: (values: Record<string, unknown>) =>
    req<{ ok: boolean; settings: import('./types').SettingView[] }>('/api/v1/settings', {
      method: 'PUT',
      body: JSON.stringify(values),
    }),

  disconnectOAuth: (id: string) =>
    req<{ ok: boolean }>(`/api/v1/oauth/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listMCPConnections: () =>
    req<{ connections: { id: string; name: string; created: number; expires: number }[] }>('/api/v1/mcp/connections'),
  revokeMCPConnection: (id: string) =>
    req<{ ok: boolean; revoked: boolean }>(`/api/v1/mcp/connections/${encodeURIComponent(id)}`, { method: 'DELETE' }),
};
