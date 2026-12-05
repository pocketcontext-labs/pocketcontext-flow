import { useEffect, useState, useCallback } from 'react';
import { api } from './api';
import { FlowGraph } from './components/FlowGraph';
import type { AppInfo, ApprovalRecord, RunDetail, RunRecord } from './types';

type Tab = 'activity' | 'setup' | 'fix';

function statusPillClass(status: string): string {
  switch (status) {
    case 'completed': return 'pill pill-green';
    case 'failed': return 'pill pill-red';
    case 'needs_attention':
    case 'waiting_approval':
    case 'waiting_timer': return 'pill pill-amber';
    case 'running':
    case 'queued': return 'pill pill-blue';
    default: return 'pill pill-gray';
  }
}

function humanStatus(status: string): string {
  switch (status) {
    case 'completed': return 'Completed';
    case 'failed': return 'Failed';
    case 'needs_attention': return 'Needs attention';
    case 'waiting_approval': return 'Waiting for approval';
    case 'waiting_timer': return 'Waiting on timer';
    case 'running': return 'Running';
    case 'queued': return 'Queued';
    case 'cancelled': return 'Cancelled';
    default: return status;
  }
}

function fmtTime(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString();
}

export function App() {
  const [auth, setAuth] = useState<{ loaded: boolean; authenticated: boolean; local: boolean; email: string; owner_hint: string }>({
    loaded: false, authenticated: false, local: false, email: '', owner_hint: '',
  });
  const [codeSent, setCodeSent] = useState(false);
  const [loginCode, setLoginCode] = useState('');
  const [loginErr, setLoginErr] = useState('');

  const [tab, setTab] = useState<Tab>('activity');
  const [appInfo, setAppInfo] = useState<AppInfo | null>(null);
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [runDetail, setRunDetail] = useState<RunDetail | null>(null);
  const [selectedStepId, setSelectedStepId] = useState<string | null>(null);
  const [approvals, setApprovals] = useState<ApprovalRecord[]>([]);
  const [approvalComment, setApprovalComment] = useState('');

  // Run now modal
  const [showRunModal, setShowRunModal] = useState(false);
  const [manualInput, setManualInput] = useState('{}');

  // Replay modal
  const [replayTarget, setReplayTarget] = useState<{ runId: string; stepId: string; input: string } | null>(null);

  // Setup state
  const [secretDrafts, setSecretDrafts] = useState<Record<string, string>>({});
  const [secretMsg, setSecretMsg] = useState<Record<string, string>>({});
  const [settingDrafts, setSettingDrafts] = useState<Record<string, unknown>>({});
  const [settingsSaved, setSettingsSaved] = useState('');

  // Fix with AI state
  const [aiBundleText, setAiBundleText] = useState('');
  const [mcpToken, setMcpToken] = useState('');
  const [toast, setToast] = useState('');

  const flash = (msg: string) => {
    setToast(msg);
    setTimeout(() => setToast(''), 3200);
  };

  const loadAuth = useCallback(async () => {
    try {
      const st = await api.authState();
      setAuth({ loaded: true, ...st });
    } catch {
      setAuth({ loaded: true, authenticated: false, local: false, email: '', owner_hint: '' });
    }
  }, []);

  const loadAll = useCallback(async () => {
    try {
      const [info, runsRes, apprRes] = await Promise.all([
        api.getApp(),
        api.listRuns(),
        api.listApprovals('pending'),
      ]);
      setAppInfo(info);
      setRuns(runsRes.runs || []);
      setApprovals(apprRes.approvals || []);
      const drafts: Record<string, unknown> = {};
      for (const s of info.settings) drafts[s.name] = s.value;
      setSettingDrafts(drafts);
      if (info.manual?.example_json && manualInput === '{}') {
        setManualInput(info.manual.example_json);
      }
      if (!selectedRunId && runsRes.runs?.length) {
        setSelectedRunId(runsRes.runs[0].id);
      }
      if (!info.setup_summary.complete && runsRes.runs?.length === 0) {
        setTab('setup');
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

  useEffect(() => {
    loadAuth();
  }, [loadAuth]);

  useEffect(() => {
    if (!auth.authenticated) return;
    loadAll();
    const es = new EventSource('/api/v1/events');
    es.addEventListener('update', () => {
      loadAll();
      if (selectedRunId) loadRunDetail(selectedRunId);
    });
    return () => es.close();
  }, [auth.authenticated, loadAll, loadRunDetail, selectedRunId]);

  useEffect(() => {
    if (auth.authenticated && selectedRunId) {
      loadRunDetail(selectedRunId);
    }
  }, [auth.authenticated, selectedRunId, loadRunDetail]);

  if (!auth.loaded) {
    return <div className="login-shell"><p className="muted">Loading PocketContext Flow…</p></div>;
  }

  if (!auth.authenticated) {
    return (
      <div className="login-shell">
        <div className="login-card">
          <div className="brand-group">
            <div className="logo-mark">F</div>
            <div className="title-stack">
              <h1>PocketContext Flow</h1>
              <p>Sign in with your Drop owner email</p>
            </div>
          </div>
          {!codeSent ? (
            <>
              <p className="muted" style={{ margin: 0 }}>
                We’ll send a one-time 6-digit login code to <strong>{auth.owner_hint || 'your verified email'}</strong>.
              </p>
              <button
                className="btn btn-primary"
                onClick={async () => {
                  setLoginErr('');
                  try {
                    await api.sendCode();
                    setCodeSent(true);
                  } catch (e) {
                    setLoginErr((e as Error).message);
                  }
                }}
              >
                Email me a 6-digit code
              </button>
            </>
          ) : (
            <>
              <p className="muted" style={{ margin: 0 }}>
                Enter the 6-digit code sent to <strong>{auth.owner_hint}</strong>:
              </p>
              <input
                type="text"
                inputMode="numeric"
                maxLength={6}
                placeholder="123456"
                value={loginCode}
                onChange={(e) => setLoginCode(e.target.value)}
              />
              <button
                className="btn btn-primary"
                onClick={async () => {
                  setLoginErr('');
                  try {
                    await api.verifyCode(loginCode);
                    await loadAuth();
                  } catch (e) {
                    setLoginErr((e as Error).message);
                  }
                }}
              >
                Sign in
              </button>
              <button className="btn" onClick={() => setCodeSent(false)}>Send a new code</button>
            </>
          )}
          {loginErr && <p style={{ color: 'var(--red)', fontSize: 13, margin: 0 }}>{loginErr}</p>}
        </div>
      </div>
    );
  }

  const failingRuns = runs.filter((r) => r.status === 'failed' || r.status === 'needs_attention');

  return (
    <div>
      <header className="topbar">
        <div className="brand-group">
          <div className="logo-mark">F</div>
          <div className="title-stack">
            <h1>{appInfo?.name || 'PocketContext Flow'}</h1>
            <p>{appInfo?.description || 'Single-binary automation'}</p>
          </div>
          <span className={appInfo?.local ? 'pill pill-blue' : 'pill pill-green'}>
            {appInfo?.local ? 'Local' : 'Hosted on Drop'}
          </span>
        </div>

        <nav className="nav-tabs">
          <button className={`nav-tab ${tab === 'activity' ? 'active' : ''}`} onClick={() => setTab('activity')}>
            Activity
            {approvals.length > 0 && <span className="pill pill-amber">{approvals.length}</span>}
          </button>
          <button className={`nav-tab ${tab === 'setup' ? 'active' : ''}`} onClick={() => setTab('setup')}>
            Setup
            {appInfo && !appInfo.setup_summary.complete && <span className="pill pill-amber">Required</span>}
          </button>
          <button className={`nav-tab ${tab === 'fix' ? 'active' : ''}`} onClick={() => setTab('fix')}>
            Fix with AI
            {failingRuns.length > 0 && <span className="pill pill-red">{failingRuns.length}</span>}
          </button>
        </nav>

        <div className="actions">
          <button className="btn btn-primary" onClick={() => setShowRunModal(true)}>Run Now</button>
          {!auth.local && (
            <button className="btn" onClick={async () => { await api.logout(); await loadAuth(); }}>Sign out</button>
          )}
        </div>
      </header>

      <main className="container">
        {toast && <div className="card" style={{ background: '#0f172a', color: '#fff', padding: '10px 16px' }}>{toast}</div>}

        {/* Human-in-the-Loop Pending Approvals Banner */}
        {approvals.map((ap) => (
          <div className="banner-approval" key={ap.id}>
            <div className="row" style={{ justifyContent: 'space-between' }}>
              <div>
                <span className="pill pill-amber">Approval Needed</span>
                <strong style={{ marginLeft: 10 }}>{ap.title}</strong>
              </div>
              <span className="muted">Run {ap.run_id} · Step {ap.step_id}</span>
            </div>
            {ap.description && <p style={{ margin: 0, fontSize: 13 }}>{ap.description}</p>}
            {ap.summary !== undefined && ap.summary !== null && (
              <pre className="code-box">{JSON.stringify(ap.summary, null, 2)}</pre>
            )}
            <div className="row">
              <input
                style={{ maxWidth: 340 }}
                placeholder="Optional note (e.g. Looks good!)"
                value={approvalComment}
                onChange={(e) => setApprovalComment(e.target.value)}
              />
              <button
                className="btn btn-green"
                onClick={async () => {
                  await api.decideApproval(ap.id, true, approvalComment);
                  setApprovalComment('');
                  flash('Approved — workflow resumed!');
                  await loadAll();
                }}
              >
                {ap.approve_text || 'Approve'}
              </button>
              <button
                className="btn btn-danger"
                onClick={async () => {
                  await api.decideApproval(ap.id, false, approvalComment);
                  setApprovalComment('');
                  flash('Rejected — decision recorded.');
                  await loadAll();
                }}
              >
                {ap.reject_text || 'Reject'}
              </button>
            </div>
          </div>
        ))}

        {/* TAB 1: ACTIVITY */}
        {tab === 'activity' && appInfo && (
          <>
            <section className="card">
              <div className="card-header">
                <div>
                  <h2 className="card-title">Workflow Map</h2>
                  <p className="muted" style={{ margin: 0 }}>Click any step to inspect what happened in the selected run.</p>
                </div>
                <span className="muted">v{appInfo.version} · graph {appInfo.graph_version}</span>
              </div>
              <FlowGraph
                workflow={appInfo.workflow}
                stepRuns={runDetail?.steps || []}
                selectedStepId={selectedStepId}
                onSelectStep={(id) => setSelectedStepId(id)}
              />
            </section>

            <div className="split-grid">
              <section className="card">
                <div className="card-header">
                  <h2 className="card-title">Recent Runs ({runs.length})</h2>
                  <button className="btn" onClick={() => loadAll()}>Refresh</button>
                </div>
                {runs.length === 0 ? (
                  <p className="muted">No runs yet. Click <strong>Run Now</strong> or send a webhook to start.</p>
                ) : (
                  <div className="run-list">
                    {runs.map((r) => (
                      <button
                        key={r.id}
                        className={`run-item ${selectedRunId === r.id ? 'selected' : ''}`}
                        onClick={() => { setSelectedRunId(r.id); setSelectedStepId(null); }}
                      >
                        <div className="row" style={{ justifyContent: 'space-between', width: '100%' }}>
                          <span className={statusPillClass(r.status)}>{humanStatus(r.status)}</span>
                          <span className="muted" style={{ fontSize: 11 }}>{r.trigger_kind}</span>
                        </div>
                        <div style={{ fontSize: 12, fontWeight: 600 }}>{r.id}</div>
                        <div className="muted" style={{ fontSize: 11 }}>{fmtTime(r.created_at)}</div>
                      </button>
                    ))}
                  </div>
                )}
              </section>

              <section className="card">
                {!runDetail ? (
                  <p className="muted">Select a run to inspect every step’s input, output, and logs.</p>
                ) : (
                  <>
                    <div className="card-header">
                      <div>
                        <h2 className="card-title">Run {runDetail.run.id}</h2>
                        <p className="muted" style={{ margin: 0 }}>
                          Trigger: {runDetail.run.trigger_kind} ({runDetail.run.trigger_id || 'default'}) · Started {fmtTime(runDetail.run.created_at)}
                        </p>
                      </div>
                      <div className="row">
                        <span className={statusPillClass(runDetail.run.status)}>{humanStatus(runDetail.run.status)}</span>
                        {(runDetail.run.status === 'failed' || runDetail.run.status === 'needs_attention') && (
                          <button
                            className="btn"
                            onClick={async () => {
                              const b = await api.getAIBundle(runDetail.run.id);
                              setAiBundleText(JSON.stringify(b, null, 2));
                              setTab('fix');
                            }}
                          >
                            Fix with AI →
                          </button>
                        )}
                      </div>
                    </div>

                    {runDetail.run.error && (
                      <div style={{ background: 'var(--red-soft)', color: 'var(--red)', padding: '10px 12px', borderRadius: 8, marginBottom: 12, fontSize: 13 }}>
                        <strong>Error:</strong> {runDetail.run.error}
                      </div>
                    )}

                    {(runDetail.steps || []).map((sr) => {
                      const def = appInfo.workflow.steps.find((s) => s.id === sr.step_id);
                      const stepLogs = (runDetail.logs || []).filter((l) => l.step_id === sr.step_id);
                      const stepSubs = (runDetail.substeps || []).filter((ss) => ss.step_id === sr.step_id);
                      return (
                        <div key={sr.step_id} className={`step-card ${selectedStepId === sr.step_id ? 'selected-step' : ''}`}>
                          <div className="row" style={{ justifyContent: 'space-between' }}>
                            <div>
                              <strong>{def?.label || sr.step_id}</strong>
                              <span className="muted" style={{ marginLeft: 8 }}>({sr.step_id} · attempt {sr.attempt})</span>
                            </div>
                            <div className="row">
                              <span className={statusPillClass(sr.status)}>{humanStatus(sr.status)}</span>
                              <button
                                className="btn"
                                onClick={() => setReplayTarget({
                                  runId: runDetail.run.id,
                                  stepId: sr.step_id,
                                  input: JSON.stringify(sr.input ?? {}, null, 2),
                                })}
                              >
                                Retry from here
                              </button>
                            </div>
                          </div>
                          {sr.error && <p style={{ color: 'var(--red)', fontSize: 12, margin: '6px 0 0' }}>{sr.error}</p>}
                          <details style={{ marginTop: 8 }} open={selectedStepId === sr.step_id || sr.status === 'failed'}>
                            <summary style={{ cursor: 'pointer', fontSize: 12, fontWeight: 600, color: 'var(--text-muted)' }}>
                              Input, Output & Logs ({stepLogs.length})
                            </summary>
                            <div style={{ marginTop: 6 }}>
                              <div className="muted" style={{ fontSize: 11 }}>Input</div>
                              <pre className="code-box">{JSON.stringify(sr.input ?? {}, null, 2)}</pre>
                              {sr.output !== undefined && sr.output !== null && (
                                <>
                                  <div className="muted" style={{ fontSize: 11, marginTop: 8 }}>Output</div>
                                  <pre className="code-box">{JSON.stringify(sr.output, null, 2)}</pre>
                                </>
                              )}
                              {stepSubs.length > 0 && (
                                <>
                                  <div className="muted" style={{ fontSize: 11, marginTop: 8 }}>Checkpointed Sub-steps</div>
                                  <pre className="code-box">{JSON.stringify(stepSubs.map((x) => ({ key: x.key, status: x.status })), null, 2)}</pre>
                                </>
                              )}
                              {stepLogs.length > 0 && (
                                <>
                                  <div className="muted" style={{ fontSize: 11, marginTop: 8 }}>Logs</div>
                                  <pre className="code-box">
                                    {stepLogs.map((l) => `[${l.level.toUpperCase()}] ${l.message}`).join('\n')}
                                  </pre>
                                </>
                              )}
                            </div>
                          </details>
                        </div>
                      );
                    })}
                  </>
                )}
              </section>
            </div>
          </>
        )}

        {/* TAB 2: SETUP */}
        {tab === 'setup' && appInfo && (
          <>
            <section className="card">
              <div className="card-header">
                <div>
                  <h2 className="card-title">Connections & API Keys</h2>
                  <p className="muted" style={{ margin: 0 }}>
                    Stored encrypted inside this workflow’s private volume. Values are write-only and never shown again.
                  </p>
                </div>
                <span className={appInfo.setup_summary.complete ? 'pill pill-green' : 'pill pill-amber'}>
                  {appInfo.setup_summary.required_ready} / {appInfo.setup_summary.required_total} required ready
                </span>
              </div>

              {appInfo.secrets.length === 0 ? (
                <p className="muted">This workflow does not require any API keys.</p>
              ) : (
                appInfo.secrets.map((sec) => (
                  <div className="field-group" key={sec.name}>
                    <div className="row" style={{ justifyContent: 'space-between' }}>
                      <div>
                        <strong>{sec.label}</strong>
                        {sec.required && <span className="pill pill-blue" style={{ marginLeft: 8 }}>Required</span>}
                        {sec.configured && <span className="pill pill-green" style={{ marginLeft: 6 }}>Saved ({sec.hint})</span>}
                      </div>
                      {sec.help_url && <a href={sec.help_url} target="_blank" rel="noreferrer" style={{ fontSize: 12 }}>Where to find this ↗</a>}
                    </div>
                    {sec.description && <p className="muted" style={{ margin: 0 }}>{sec.description}</p>}
                    <div className="row">
                      <input
                        type="password"
                        style={{ maxWidth: 380 }}
                        placeholder={sec.configured ? 'Enter new value to replace…' : (sec.placeholder || 'Paste key here…')}
                        value={secretDrafts[sec.name] || ''}
                        onChange={(e) => setSecretDrafts({ ...secretDrafts, [sec.name]: e.target.value })}
                      />
                      <button
                        className="btn btn-primary"
                        disabled={!secretDrafts[sec.name]}
                        onClick={async () => {
                          try {
                            await api.saveSecret(sec.name, secretDrafts[sec.name]);
                            setSecretDrafts({ ...secretDrafts, [sec.name]: '' });
                            setSecretMsg({ ...secretMsg, [sec.name]: 'Saved securely!' });
                            await loadAll();
                          } catch (e) {
                            setSecretMsg({ ...secretMsg, [sec.name]: (e as Error).message });
                          }
                        }}
                      >
                        Save
                      </button>
                      {sec.has_test && sec.configured && (
                        <button
                          className="btn"
                          onClick={async () => {
                            const res = await api.testSecret(sec.name);
                            setSecretMsg({ ...secretMsg, [sec.name]: res.ok ? (res.message || 'Connected!') : `Failed: ${res.error}` });
                          }}
                        >
                          Test Connection
                        </button>
                      )}
                      {sec.configured && (
                        <button
                          className="btn btn-danger"
                          onClick={async () => {
                            await api.deleteSecret(sec.name);
                            setSecretMsg({ ...secretMsg, [sec.name]: 'Removed.' });
                            await loadAll();
                          }}
                        >
                          Remove
                        </button>
                      )}
                    </div>
                    {secretMsg[sec.name] && <p className="muted" style={{ margin: 0 }}>{secretMsg[sec.name]}</p>}
                  </div>
                ))
              )}

              {appInfo.oauth2.length > 0 && (
                <div style={{ marginTop: 18 }}>
                  <h3 className="card-title" style={{ marginBottom: 8 }}>OAuth2 Accounts</h3>
                  {appInfo.oauth2.map((op) => (
                    <div className="field-group" key={op.id}>
                      <div className="row" style={{ justifyContent: 'space-between' }}>
                        <div>
                          <strong>{op.label}</strong>
                          <span className={op.connected ? 'pill pill-green' : 'pill pill-gray'} style={{ marginLeft: 8 }}>
                            {op.connected ? 'Connected' : 'Not connected'}
                          </span>
                        </div>
                        <div className="row">
                          <a className="btn btn-primary" href={`/auth/oauth/${op.id}/start`} style={{ textDecoration: 'none' }}>
                            {op.connected ? 'Reconnect' : 'Connect'}
                          </a>
                          {op.connected && (
                            <button className="btn btn-danger" onClick={async () => { await api.disconnectOAuth(op.id); await loadAll(); }}>
                              Disconnect
                            </button>
                          )}
                        </div>
                      </div>
                      <p className="muted" style={{ margin: 0 }}>Callback URL: <code>{op.callback_url}</code></p>
                    </div>
                  ))}
                </div>
              )}
            </section>

            {appInfo.settings.length > 0 && (
              <section className="card">
                <div className="card-header">
                  <div>
                    <h2 className="card-title">Workflow Settings</h2>
                    <p className="muted" style={{ margin: 0 }}>Change prompts, thresholds, or destinations anytime without redeploying.</p>
                  </div>
                  <button
                    className="btn btn-primary"
                    onClick={async () => {
                      await api.saveSettings(settingDrafts);
                      setSettingsSaved('Settings saved!');
                      setTimeout(() => setSettingsSaved(''), 2500);
                      await loadAll();
                    }}
                  >
                    Save Settings
                  </button>
                </div>
                {settingsSaved && <p style={{ color: 'var(--green)', fontSize: 13, margin: '0 0 8px' }}>{settingsSaved}</p>}
                {appInfo.settings.map((st) => (
                  <div className="field-group" key={st.name}>
                    <label style={{ fontWeight: 600, fontSize: 13 }}>{st.label}</label>
                    {st.description && <p className="muted" style={{ margin: 0 }}>{st.description}</p>}
                    {st.kind === 'textarea' ? (
                      <textarea
                        rows={3}
                        value={String(settingDrafts[st.name] ?? '')}
                        onChange={(e) => setSettingDrafts({ ...settingDrafts, [st.name]: e.target.value })}
                      />
                    ) : st.kind === 'number' ? (
                      <input
                        type="number"
                        style={{ maxWidth: 200 }}
                        value={Number(settingDrafts[st.name] ?? 0)}
                        onChange={(e) => setSettingDrafts({ ...settingDrafts, [st.name]: Number(e.target.value) })}
                      />
                    ) : st.kind === 'bool' ? (
                      <label className="row" style={{ fontSize: 13 }}>
                        <input
                          type="checkbox"
                          style={{ width: 18, height: 18 }}
                          checked={Boolean(settingDrafts[st.name])}
                          onChange={(e) => setSettingDrafts({ ...settingDrafts, [st.name]: e.target.checked })}
                        />
                        Enabled
                      </label>
                    ) : st.kind === 'select' && st.options ? (
                      <select
                        style={{ maxWidth: 280 }}
                        value={String(settingDrafts[st.name] ?? '')}
                        onChange={(e) => setSettingDrafts({ ...settingDrafts, [st.name]: e.target.value })}
                      >
                        {st.options.map((opt) => <option key={opt} value={opt}>{opt}</option>)}
                      </select>
                    ) : (
                      <input
                        type="text"
                        style={{ maxWidth: 420 }}
                        value={String(settingDrafts[st.name] ?? '')}
                        onChange={(e) => setSettingDrafts({ ...settingDrafts, [st.name]: e.target.value })}
                      />
                    )}
                  </div>
                ))}
              </section>
            )}

            <section className="card">
              <h2 className="card-title" style={{ marginBottom: 8 }}>Triggers</h2>
              {appInfo.webhooks.map((wh) => (
                <div className="field-group" key={wh.id}>
                  <div className="row" style={{ justifyContent: 'space-between' }}>
                    <strong>Webhook: {wh.label}</strong>
                    <button className="btn" onClick={() => { navigator.clipboard?.writeText(wh.url); flash('Webhook URL copied!'); }}>
                      Copy URL
                    </button>
                  </div>
                  <p className="muted" style={{ margin: 0 }}>{wh.description}</p>
                  <pre className="code-box">{`POST ${wh.url}`}</pre>
                </div>
              ))}
              {appInfo.crons.map((c) => (
                <div className="field-group" key={c.id}>
                  <strong>Schedule: {c.label}</strong>
                  <p className="muted" style={{ margin: 0 }}>
                    Cron: <code>{c.expr}</code> ({c.timezone || 'UTC'}) — job name: <code>{c.id}</code>
                  </p>
                </div>
              ))}
            </section>
          </>
        )}

        {/* TAB 3: FIX WITH AI */}
        {tab === 'fix' && appInfo && (
          <>
            <section className="card">
              <h2 className="card-title" style={{ marginBottom: 6 }}>Fix Issues with Your AI Agent</h2>
              <p className="muted" style={{ marginTop: 0 }}>
                Export a secret-redacted error bundle for any failed or paused run and paste it into Claude Code, Codex, or Antigravity so it can reproduce the issue locally and redeploy.
              </p>

              {failingRuns.length === 0 ? (
                <p className="muted">Everything looks healthy — no failed runs right now.</p>
              ) : (
                failingRuns.map((r) => (
                  <div className="field-group" key={r.id}>
                    <div className="row" style={{ justifyContent: 'space-between' }}>
                      <div>
                        <span className={statusPillClass(r.status)}>{humanStatus(r.status)}</span>
                        <strong style={{ marginLeft: 8 }}>{r.id}</strong>
                        <span className="muted" style={{ marginLeft: 8 }}>step: {r.current_step_id}</span>
                      </div>
                      <button
                        className="btn btn-primary"
                        onClick={async () => {
                          const b = await api.getAIBundle(r.id);
                          const txt = JSON.stringify(b, null, 2);
                          setAiBundleText(txt);
                          navigator.clipboard?.writeText(txt);
                          flash('Copied secret-redacted error bundle for AI!');
                        }}
                      >
                        Copy Error Bundle for AI
                      </button>
                    </div>
                    <p style={{ color: 'var(--red)', fontSize: 13, margin: 0 }}>{r.error}</p>
                  </div>
                ))
              )}

              {aiBundleText && (
                <div style={{ marginTop: 12 }}>
                  <div className="row" style={{ justifyContent: 'space-between' }}>
                    <strong style={{ fontSize: 13 }}>Exported Bundle (Secrets Redacted)</strong>
                    <button className="btn" onClick={() => { navigator.clipboard?.writeText(aiBundleText); flash('Copied!'); }}>Copy JSON</button>
                  </div>
                  <pre className="code-box" style={{ maxHeight: 340 }}>{aiBundleText}</pre>
                </div>
              )}
            </section>

            <section className="card">
              <div className="card-header">
                <div>
                  <h2 className="card-title">Direct AI Inspection (Read-Only MCP)</h2>
                  <p className="muted" style={{ margin: 0 }}>
                    Connect your coding agent directly to <code>{appInfo.origin}/mcp</code> so it can inspect runs and pull fixtures automatically (never exposes secrets).
                  </p>
                </div>
                <button
                  className="btn"
                  onClick={async () => {
                    const res = await api.createMCPToken();
                    setMcpToken(res.token);
                    flash('Generated personal MCP token (shown once).');
                  }}
                >
                  Generate MCP Token
                </button>
              </div>
              {mcpToken && (
                <pre className="code-box">{`URL: ${appInfo.origin}/mcp\nAuthorization: Bearer ${mcpToken}`}</pre>
              )}
            </section>
          </>
        )}
      </main>

      {/* Run Now Modal */}
      {showRunModal && (
        <div className="modal-backdrop" onClick={() => setShowRunModal(false)}>
          <div className="modal-box" onClick={(e) => e.stopPropagation()}>
            <h2 className="card-title">{appInfo?.manual?.label || 'Run Workflow Now'}</h2>
            <p className="muted" style={{ margin: 0 }}>{appInfo?.manual?.description || 'Provide JSON input for a test or manual run.'}</p>
            <textarea rows={7} style={{ fontFamily: 'monospace', fontSize: 12 }} value={manualInput} onChange={(e) => setManualInput(e.target.value)} />
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setShowRunModal(false)}>Cancel</button>
              <button
                className="btn btn-primary"
                onClick={async () => {
                  try {
                    const parsed = JSON.parse(manualInput || '{}');
                    const res = await api.startRun(parsed);
                    setShowRunModal(false);
                    setSelectedRunId(res.run.id);
                    setTab('activity');
                    flash(`Started run ${res.run.id}`);
                    await loadAll();
                  } catch (e) {
                    flash((e as Error).message);
                  }
                }}
              >
                Start Run
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Partial Replay Modal */}
      {replayTarget && (
        <div className="modal-backdrop" onClick={() => setReplayTarget(null)}>
          <div className="modal-box" onClick={(e) => e.stopPropagation()}>
            <h2 className="card-title">Retry from step “{replayTarget.stepId}”</h2>
            <p className="muted" style={{ margin: 0 }}>
              Earlier completed steps will be reused (no duplicate actions). You can optionally adjust this step’s input JSON:
            </p>
            <textarea
              rows={7}
              style={{ fontFamily: 'monospace', fontSize: 12 }}
              value={replayTarget.input}
              onChange={(e) => setReplayTarget({ ...replayTarget, input: e.target.value })}
            />
            <div className="row" style={{ justifyContent: 'flex-end' }}>
              <button className="btn" onClick={() => setReplayTarget(null)}>Cancel</button>
              <button
                className="btn btn-primary"
                onClick={async () => {
                  try {
                    const parsed = JSON.parse(replayTarget.input || '{}');
                    const res = await api.replayRun(replayTarget.runId, replayTarget.stepId, parsed);
                    setReplayTarget(null);
                    setSelectedRunId(res.run.id);
                    flash(`Replaying as ${res.run.id}`);
                    await loadAll();
                  } catch (e) {
                    flash((e as Error).message);
                  }
                }}
              >
                Retry from this step
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
