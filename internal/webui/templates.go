package webui

const htmlTemplates = `{{define "dashboard"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Praxis WebUI — Dashboard</title>
<style>
:root {
  --bg: #0f1117;
  --surface: #161b22;
  --surface-2: #1f2630;
  --border: #30363d;
  --text: #e6edf3;
  --muted: #8b949e;
  --accent: #58a6ff;
  --ok: #3fb950;
  --warn: #d29922;
  --bad: #f85149;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
header {
  background: var(--surface);
  border-bottom: 1px solid var(--border);
  padding: 1rem 1.5rem;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}
header h1 { margin: 0; font-size: 1.25rem; }
main { max-width: 1100px; margin: 0 auto; padding: 1.5rem; display: grid; gap: 1.25rem; }
.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 1rem 1.25rem;
}
.card h2 { margin: 0 0 0.75rem; font-size: 1rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
.row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 0.75rem; }
.badge {
  display: inline-block;
  padding: 0.15rem 0.55rem;
  border-radius: 999px;
  font-size: 0.75rem;
  font-weight: 600;
  background: var(--surface-2);
  border: 1px solid var(--border);
}
.badge-awaiting_approval { background: rgba(210, 153, 34, 0.18); color: var(--warn); border-color: var(--warn); }
.badge-succeeded { background: rgba(63, 185, 80, 0.18); color: var(--ok); border-color: var(--ok); }
.badge-failed, .badge-blocked, .badge-canceled { background: rgba(248, 81, 73, 0.18); color: var(--bad); border-color: var(--bad); }
.badge-running, .badge-ready { background: rgba(88, 166, 255, 0.18); color: var(--accent); border-color: var(--accent); }
table { width: 100%; border-collapse: collapse; }
th, td { text-align: left; padding: 0.6rem 0.5rem; border-bottom: 1px solid var(--border); font-size: 0.9rem; }
th { color: var(--muted); font-weight: 600; }
tr.highlight-approval { background: rgba(210, 153, 34, 0.08); }
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
button {
  background: var(--surface-2);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.45rem 0.85rem;
  cursor: pointer;
  font-size: 0.85rem;
  font-weight: 600;
}
button:hover { border-color: var(--accent); }
button.primary { border-color: var(--ok); color: var(--ok); }
button.danger { border-color: var(--bad); color: var(--bad); }
.inline-actions { display: flex; flex-wrap: wrap; gap: 0.45rem; }
.alert-ok {
  background: rgba(63, 185, 80, 0.14);
  border: 1px solid var(--ok);
  color: var(--ok);
  border-radius: 6px;
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
}
.btn-link {
  display: inline-block;
  background: var(--surface-2);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.45rem 0.85rem;
  font-size: 0.85rem;
  font-weight: 600;
  text-decoration: none;
}
.btn-link:hover { border-color: var(--accent); text-decoration: none; }
.muted { color: var(--muted); font-size: 0.85rem; }
.cards-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(320px, 1fr));
  gap: 1.25rem;
}
.metrics-pair {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 0.75rem;
  margin-top: 0.5rem;
}
.metric-box {
  background: var(--surface-2);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.65rem 0.8rem;
}
.metric-label {
  font-size: 0.78rem;
  color: var(--muted);
  text-transform: uppercase;
  letter-spacing: 0.03em;
}
.metric-value {
  font-size: 1.2rem;
  font-weight: 700;
  margin: 0.2rem 0;
}
.progress-track {
  width: 100%;
  height: 6px;
  background: #0b0e14;
  border: 1px solid var(--border);
  border-radius: 999px;
  overflow: hidden;
  margin: 0.35rem 0;
}
.progress-fill {
  height: 100%;
  background: var(--accent);
}
.progress-fill.ok { background: var(--ok); }
.progress-fill.warn { background: var(--warn); }
.progress-fill.bad { background: var(--bad); }
@media (max-width: 720px) {
  table, thead, tbody, th, td, tr { display: block; }
  thead { display: none; }
  tr { border-bottom: 1px solid var(--border); padding: 0.5rem 0; }
  td { border: none; padding: 0.25rem 0; }
}
</style>
</head>
<body>
<header>
  <h1>Praxis Control Plane</h1>
  <div class="row">
    <span class="muted">Projects: {{len .Projects}} | Tasks: {{len .Tasks}} | Awaiting Approval: {{.AwaitingCount}}</span>
    <a class="btn-link" href="{{$.BasePath}}/projects/import">Import GitHub Repo</a>
    <a class="btn-link" href="{{$.BasePath}}/objectives/new">New Objective</a>
  </div>
</header>
<main>
  {{if .Notice}}<div class="alert-ok">{{.Notice}}</div>{{end}}

  <div class="cards-grid">
    <section class="card" id="antigravity-quota-card">
      <div class="row">
        <h2>Antigravity CLI Quota (<code>{{.Quota.ProviderID}}</code>)</h2>
        <div class="inline-actions">
          <span class="badge {{.Quota.BadgeClass}}">{{.Quota.StateBadge}}</span>
          {{if .Quota.CanRefresh}}
          <form method="POST" action="{{$.BasePath}}/quota/refresh">
            <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
            <button type="submit">Refresh Quota</button>
          </form>
          {{end}}
        </div>
      </div>
      <p class="muted" style="margin: 0 0 0.5rem;">Observed: {{.Quota.ObservedAtText}}</p>
      <div class="metrics-pair">
        <div class="metric-box">
          <div class="row">
            <span class="metric-label">5h Window</span>
            <span class="badge {{.Quota.Window5h.BadgeClass}}">{{.Quota.Window5h.StateBadge}}</span>
          </div>
          <div class="metric-value">{{.Quota.Window5h.RemainingText}}</div>
          {{if .Quota.Window5h.Available}}
          <div class="progress-track">
            <div class="progress-fill {{if .Quota.Window5h.Exhausted}}bad{{else if .Quota.Window5h.Stale}}warn{{else}}ok{{end}}" style="width: {{.Quota.Window5h.BarWidthPct}}%;"></div>
          </div>
          {{end}}
          <div class="muted">Reset: {{.Quota.Window5h.ResetAtText}}</div>
        </div>
        <div class="metric-box">
          <div class="row">
            <span class="metric-label">Weekly Window</span>
            <span class="badge {{.Quota.Weekly.BadgeClass}}">{{.Quota.Weekly.StateBadge}}</span>
          </div>
          <div class="metric-value">{{.Quota.Weekly.RemainingText}}</div>
          {{if .Quota.Weekly.Available}}
          <div class="progress-track">
            <div class="progress-fill {{if .Quota.Weekly.Exhausted}}bad{{else if .Quota.Weekly.Stale}}warn{{else}}ok{{end}}" style="width: {{.Quota.Weekly.BarWidthPct}}%;"></div>
          </div>
          {{end}}
          <div class="muted">Reset: {{.Quota.Weekly.ResetAtText}}</div>
        </div>
      </div>
      {{if .Quota.Groups}}
      <table style="margin-top: 0.75rem;">
        <thead>
          <tr>
            <th>Group</th>
            <th>5h Remaining</th>
            <th>Weekly Remaining</th>
          </tr>
        </thead>
        <tbody>
          {{range .Quota.Groups}}
          <tr>
            <td>{{.GroupName}}</td>
            <td>{{.Window5h.RemainingText}}</td>
            <td>{{.Weekly.RemainingText}}</td>
          </tr>
          {{end}}
        </tbody>
      </table>
      {{end}}
    </section>

    <section class="card" id="vps-disk-card">
      <div class="row">
        <h2>VPS Disk Space</h2>
        <span class="badge {{.Disk.BadgeClass}}">{{.Disk.StateBadge}}</span>
      </div>
      <p class="muted" style="margin: 0 0 0.5rem;">Path: <code>{{.Disk.Path}}</code> | Total: {{.Disk.TotalText}}</p>
      {{if .Disk.Available}}
      <div class="progress-track">
        <div class="progress-fill {{if eq .Disk.StateBadge "low_space"}}bad{{else if eq .Disk.StateBadge "warning"}}warn{{else}}ok{{end}}" style="width: {{.Disk.BarWidthPct}}%;"></div>
      </div>
      <div class="metrics-pair">
        <div class="metric-box">
          <div class="metric-label">Free Space</div>
          <div class="metric-value">{{.Disk.FreeText}}</div>
          <div class="muted">{{.Disk.FreePctText}} available</div>
        </div>
        <div class="metric-box">
          <div class="metric-label">Used Space</div>
          <div class="metric-value">{{.Disk.UsedText}}</div>
          <div class="muted">{{.Disk.UsedPctText}} used</div>
        </div>
      </div>
      {{else}}
      <p class="muted">Disk metrics unavailable{{if .Disk.Error}}: {{.Disk.Error}}{{end}}</p>
      {{end}}
    </section>
  </div>

  <section class="card">
    <h2>Projects ({{.ProjectsRoot}})</h2>
    {{if .Projects}}
    <table>
      <thead>
        <tr>
          <th>ID</th>
          <th>Name</th>
          <th>Branch</th>
          <th>Local Copy</th>
          <th>Actions</th>
        </tr>
      </thead>
      <tbody>
        {{range .Projects}}
        <tr>
          <td><code>{{.ID}}</code></td>
          <td>{{.Name}}</td>
          <td><code>{{.TargetBranch}}</code></td>
          <td>
            {{if .LocalCopyPresent}}<span class="badge badge-succeeded">Present</span>{{else}}<span class="badge">Cleaned</span>{{end}}
          </td>
          <td>
            <div class="inline-actions">
              {{if and .GitRepo .LocalCopyPresent}}
              <form method="POST" action="{{$.BasePath}}/projects/{{.ID}}/push">
                <input type="hidden" name="csrf_token" value="{{$.CSRFToken}}">
                <button class="primary" type="submit">Push Origin</button>
              </form>
              {{end}}
              {{if .LocalCopyPresent}}
              <form method="POST" action="{{$.BasePath}}/projects/{{.ID}}/cleanup">
                <input type="hidden" name="csrf_token" value="{{$.CSRFToken}}">
                <button class="danger" type="submit">Clean Local Copy</button>
              </form>
              {{end}}
            </div>
          </td>
        </tr>
        {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="muted">No projects registered. Import a GitHub repository to begin.</p>
    {{end}}
  </section>
  <section class="card">
    <h2>Scheduler</h2>
    <div class="row">
      <div>
        <strong>Status:</strong>
        {{if .Schedule.Paused}}<span class="badge badge-failed">Paused</span>{{else}}<span class="badge badge-succeeded">Active</span>{{end}}
        <span class="muted">Window: {{.Schedule.WindowStart}}–{{.Schedule.WindowEnd}} ({{.Schedule.Timezone}}) — {{.WindowEval.Reason}}</span>
      </div>
      <form method="POST" action="{{$.BasePath}}/schedule/toggle">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <button type="submit">{{if .Schedule.Paused}}Resume Scheduler{{else}}Pause Scheduler{{end}}</button>
      </form>
    </div>
  </section>

  <section class="card">
    <h2>Tasks</h2>
    {{if .Tasks}}
    <table>
      <thead>
        <tr>
          <th>ID</th>
          <th>Title</th>
          <th>Project</th>
          <th>State</th>
          <th>Attempts</th>
        </tr>
      </thead>
      <tbody>
        {{range .Tasks}}
        <tr class="{{if eq .State "awaiting_approval"}}highlight-approval{{end}}">
          <td><a href="{{$.BasePath}}/tasks/{{.ID}}">{{.ID}}</a></td>
          <td><a href="{{$.BasePath}}/tasks/{{.ID}}">{{.Title}}</a></td>
          <td>{{.ProjectID}}</td>
          <td><span class="badge badge-{{.State}}">{{.State}}</span></td>
          <td>{{.Attempts}}/{{.MaxAttempts}}</td>
        </tr>
        {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="muted">No tasks recorded.</p>
    {{end}}
  </section>
</main>
</body>
</html>
{{end}}

{{define "task_detail"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Task {{.Task.ID}} — Praxis WebUI</title>
<style>
:root {
  --bg: #0f1117;
  --surface: #161b22;
  --surface-2: #1f2630;
  --border: #30363d;
  --text: #e6edf3;
  --muted: #8b949e;
  --accent: #58a6ff;
  --ok: #3fb950;
  --warn: #d29922;
  --bad: #f85149;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
header {
  background: var(--surface);
  border-bottom: 1px solid var(--border);
  padding: 1rem 1.5rem;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}
header h1 { margin: 0; font-size: 1.2rem; }
main { max-width: 1100px; margin: 0 auto; padding: 1.5rem; display: grid; gap: 1.25rem; }
.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 1rem 1.25rem;
}
.card h2 { margin: 0 0 0.75rem; font-size: 1rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
.actions { display: flex; flex-wrap: wrap; gap: 0.75rem; }
.badge {
  display: inline-block;
  padding: 0.15rem 0.55rem;
  border-radius: 999px;
  font-size: 0.75rem;
  font-weight: 600;
  background: var(--surface-2);
  border: 1px solid var(--border);
}
.badge-awaiting_approval { background: rgba(210, 153, 34, 0.18); color: var(--warn); border-color: var(--warn); }
.badge-succeeded { background: rgba(63, 185, 80, 0.18); color: var(--ok); border-color: var(--ok); }
.badge-failed, .badge-blocked, .badge-canceled { background: rgba(248, 81, 73, 0.18); color: var(--bad); border-color: var(--bad); }
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
button {
  background: var(--surface-2);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.5rem 0.9rem;
  cursor: pointer;
  font-size: 0.85rem;
  font-weight: 600;
}
button.primary { border-color: var(--ok); color: var(--ok); }
button.danger { border-color: var(--bad); color: var(--bad); }
.alert-ok {
  background: rgba(63, 185, 80, 0.14);
  border: 1px solid var(--ok);
  color: var(--ok);
  border-radius: 6px;
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
}
pre.diff {
  background: #0b0e14;
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.75rem;
  overflow-x: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.82rem;
  margin: 0;
}
.diff-line { display: block; white-space: pre; }
.diff-add { color: #3fb950; background: rgba(63, 185, 80, 0.12); }
.diff-del { color: #f85149; background: rgba(248, 81, 73, 0.12); }
.diff-hunk { color: #58a6ff; background: rgba(88, 166, 255, 0.10); }
.muted { color: var(--muted); font-size: 0.85rem; }
</style>
</head>
<body>
<header>
  <h1><a href="{{$.BasePath}}/">← Dashboard</a> / Task {{.Task.ID}}</h1>
  <span class="badge badge-{{.Task.State}}">{{.Task.State}}</span>
</header>
<main>
  {{if .Notice}}<div class="alert-ok">{{.Notice}}</div>{{end}}
  <section class="card">
    <h2>{{.Task.Title}}</h2>
    <p>{{.Task.Objective}}</p>
    <p class="muted">Project: {{.Task.ProjectID}} | Kind: {{.Task.Kind}} | Attempts: {{.Task.Attempts}}/{{.Task.MaxAttempts}}</p>
    {{if .Task.BlockReason}}<p class="muted">Block Reason: {{.Task.BlockReason}}</p>{{end}}
  </section>

  <section class="card">
    <h2>Actions</h2>
    <div class="actions">
      {{if eq .Task.State "awaiting_approval"}}
      <form method="POST" action="{{$.BasePath}}/tasks/{{.Task.ID}}/promote">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <button class="primary" type="submit">Approve &amp; Promote</button>
      </form>
      <form method="POST" action="{{$.BasePath}}/tasks/{{.Task.ID}}/reject">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <button class="danger" type="submit">Reject</button>
      </form>
      {{end}}
      {{if .CanPush}}
      <form method="POST" action="{{$.BasePath}}/tasks/{{.Task.ID}}/push">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <button class="primary" type="submit">Push to Origin</button>
      </form>
      {{end}}
      <form method="POST" action="{{$.BasePath}}/tasks/{{.Task.ID}}/cancel">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <button type="submit">Cancel</button>
      </form>
      <form method="POST" action="{{$.BasePath}}/tasks/{{.Task.ID}}/retry">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <button type="submit">Retry</button>
      </form>
    </div>
  </section>

  <section class="card">
    <h2>Candidate Diff</h2>
    {{if .DiffLines}}
    <pre class="diff">{{range .DiffLines}}<span class="diff-line {{.Class}}">{{.Text}}</span>{{end}}</pre>
    {{else}}
    <p class="muted">No diff available.</p>
    {{end}}
  </section>

  <section class="card">
    <h2>Events ({{len .Events}})</h2>
    {{if .Events}}
    <ul>
      {{range .Events}}
      <li><code>{{.RecordedAt}}</code> — <strong>{{.EventType}}</strong>: {{.Message}}</li>
      {{end}}
    </ul>
    {{else}}
    <p class="muted">No events recorded.</p>
    {{end}}
  </section>
</main>
</body>
</html>
{{end}}

{{define "objective_new"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>New Objective — Praxis WebUI</title>
<style>
:root {
  --bg: #0f1117;
  --surface: #161b22;
  --surface-2: #1f2630;
  --border: #30363d;
  --text: #e6edf3;
  --muted: #8b949e;
  --accent: #58a6ff;
  --ok: #3fb950;
  --bad: #f85149;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
header {
  background: var(--surface);
  border-bottom: 1px solid var(--border);
  padding: 1rem 1.5rem;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}
header h1 { margin: 0; font-size: 1.2rem; }
main { max-width: 860px; margin: 0 auto; padding: 1.5rem; display: grid; gap: 1.25rem; }
.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 1.25rem;
}
.card h2 { margin: 0 0 0.75rem; font-size: 1rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
.field { display: grid; gap: 0.35rem; margin-bottom: 1rem; }
label { font-size: 0.88rem; font-weight: 600; color: var(--text); }
input[type="text"], select, textarea {
  width: 100%;
  background: #0b0e14;
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.55rem 0.7rem;
  font-family: inherit;
  font-size: 0.9rem;
}
textarea { min-height: 84px; resize: vertical; }
input:focus, select:focus, textarea:focus { outline: none; border-color: var(--accent); }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 0.75rem; margin-top: 0.5rem; }
button {
  background: var(--surface-2);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.55rem 1rem;
  cursor: pointer;
  font-size: 0.88rem;
  font-weight: 600;
}
button.primary { border-color: var(--ok); color: var(--ok); }
button:hover { border-color: var(--accent); }
button.primary { border-color: var(--ok); color: var(--ok); }
button.danger { border-color: var(--bad); color: var(--bad); }
.inline-actions { display: flex; flex-wrap: wrap; gap: 0.45rem; }
.alert-ok {
  background: rgba(63, 185, 80, 0.14);
  border: 1px solid var(--ok);
  color: var(--ok);
  border-radius: 6px;
  padding: 0.6rem 0.9rem;
  font-size: 0.88rem;
}
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
.alert-error {
  background: rgba(248, 81, 73, 0.14);
  border: 1px solid var(--bad);
  color: var(--bad);
  border-radius: 6px;
  padding: 0.65rem 0.85rem;
  margin-bottom: 1rem;
  font-size: 0.88rem;
}
.muted { color: var(--muted); font-size: 0.85rem; }
.step-indicator {
  font-size: 0.8rem;
  font-weight: 600;
  color: var(--accent);
  background: rgba(88, 166, 255, 0.14);
  border: 1px solid var(--accent);
  border-radius: 999px;
  padding: 0.15rem 0.65rem;
}
</style>
</head>
<body>
<header>
  <h1><a href="{{$.BasePath}}/">← Dashboard</a> / New Objective</h1>
  <span class="step-indicator">{{if eq .Step "refine"}}Step 2 of 2: Scope Refinement{{else}}Step 1 of 2: Objective Draft{{end}}</span>
</header>
<main>
  <section class="card">
    {{if .Error}}<div class="alert-error">{{.Error}}</div>{{end}}

    {{if not .Projects}}
      <p class="muted">No projects registered. Register an active project before creating an objective.</p>
    {{else if eq .Step "refine"}}
      <h2>Scope Refinement Questions</h2>
      <p class="muted">Confirm boundaries and verification checks before generating and enqueueing the execution plan.</p>
      <form method="POST" action="{{$.BasePath}}/objectives/enqueue">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <div class="field">
          <label for="project_id">Project</label>
          <select id="project_id" name="project_id" required>
            {{range .Projects}}
            <option value="{{.ID}}" {{if eq .ID $.SelectedProjectID}}selected{{end}}>{{.Name}} ({{.ID}})</option>
            {{end}}
          </select>
        </div>
        <div class="field">
          <label for="title">Title</label>
          <input id="title" type="text" name="title" value="{{.Title}}" required>
        </div>
        <div class="field">
          <label for="goal">Objective Summary</label>
          <textarea id="goal" name="goal" required>{{.Goal}}</textarea>
        </div>
        <input type="hidden" name="allowed_scope" value="{{.AllowedScope}}">
        <input type="hidden" name="constraints" value="{{.Constraints}}">

        {{range .Questions}}
        <div class="field">
          <label for="{{.Key}}">{{.Label}}</label>
          <textarea id="{{.Key}}" name="{{.Key}}" placeholder="{{.Placeholder}}">{{.Value}}</textarea>
        </div>
        {{end}}

        <div class="actions">
          <button class="primary" type="submit">Generate &amp; Enqueue Plan</button>
          <a href="{{$.BasePath}}/objectives/new?project_id={{.SelectedProjectID}}">Reset Draft</a>
        </div>
      </form>
    {{else}}
      <h2>Define Objective</h2>
      <p class="muted">Describe the desired outcome. Next, structured scope refinement questions will bound the execution plan.</p>
      <form method="POST" action="{{$.BasePath}}/objectives/refine">
        <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
        <div class="field">
          <label for="project_id">Project</label>
          <select id="project_id" name="project_id" required>
            {{range .Projects}}
            <option value="{{.ID}}" {{if eq .ID $.SelectedProjectID}}selected{{end}}>{{.Name}} ({{.ID}})</option>
            {{end}}
          </select>
        </div>
        <div class="field">
          <label for="title">Title</label>
          <input id="title" type="text" name="title" value="{{.Title}}" placeholder="e.g. Harden WebUI session headers" required>
        </div>
        <div class="field">
          <label for="goal">Objective Summary</label>
          <textarea id="goal" name="goal" placeholder="Concise description of what should be implemented or fixed" required>{{.Goal}}</textarea>
        </div>
        <div class="field">
          <label for="allowed_scope">Initial Scope Hint (optional)</label>
          <input id="allowed_scope" type="text" name="allowed_scope" value="{{.AllowedScope}}" placeholder="e.g. internal/webui/">
        </div>
        <div class="field">
          <label for="constraints">Initial Constraints (optional)</label>
          <input id="constraints" type="text" name="constraints" value="{{.Constraints}}" placeholder="e.g. Preserve existing routes and zero third-party deps">
        </div>
        <div class="actions">
          <button class="primary" type="submit">Continue to Scope Refinement</button>
          <a href="{{$.BasePath}}/">Cancel</a>
        </div>
      </form>
    {{end}}
  </section>
</main>
</body>
</html>
{{end}}

{{define "project_import"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Import GitHub Repository — Praxis WebUI</title>
<style>
:root {
  --bg: #0f1117;
  --surface: #161b22;
  --surface-2: #1f2630;
  --border: #30363d;
  --text: #e6edf3;
  --muted: #8b949e;
  --accent: #58a6ff;
  --ok: #3fb950;
  --bad: #f85149;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
header {
  background: var(--surface);
  border-bottom: 1px solid var(--border);
  padding: 1rem 1.5rem;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}
header h1 { margin: 0; font-size: 1.2rem; }
main { max-width: 760px; margin: 0 auto; padding: 1.5rem; display: grid; gap: 1.25rem; }
.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 1.25rem;
}
.card h2 { margin: 0 0 0.75rem; font-size: 1rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
.field { display: grid; gap: 0.35rem; margin-bottom: 1rem; }
label { font-size: 0.88rem; font-weight: 600; color: var(--text); }
input[type="text"] {
  width: 100%;
  background: #0b0e14;
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.55rem 0.7rem;
  font-family: inherit;
  font-size: 0.9rem;
}
input:focus { outline: none; border-color: var(--accent); }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 0.75rem; margin-top: 0.5rem; }
button {
  background: var(--surface-2);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 0.55rem 1rem;
  cursor: pointer;
  font-size: 0.88rem;
  font-weight: 600;
}
button.primary { border-color: var(--ok); color: var(--ok); }
button:hover { border-color: var(--accent); }
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
.alert-error {
  background: rgba(248, 81, 73, 0.14);
  border: 1px solid var(--bad);
  color: var(--bad);
  border-radius: 6px;
  padding: 0.65rem 0.85rem;
  margin-bottom: 1rem;
  font-size: 0.88rem;
}
.muted { color: var(--muted); font-size: 0.85rem; }
</style>
</head>
<body>
<header>
  <h1><a href="{{$.BasePath}}/">← Dashboard</a> / Import Repository</h1>
</header>
<main>
  <section class="card">
    <h2>Clone GitHub Repository</h2>
    <p class="muted">Clones into <code>{{.ProjectsRoot}}/&lt;project_id&gt;</code> and registers the project in Praxis.</p>
    {{if .Error}}<div class="alert-error">{{.Error}}</div>{{end}}
    <form method="POST" action="{{$.BasePath}}/projects/import">
      <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
      <div class="field">
        <label for="repo_url">GitHub Repository (owner/repo, HTTPS, or SSH)</label>
        <input id="repo_url" type="text" name="repo_url" value="{{.RepoURL}}" placeholder="e.g. owner/repo or https://github.com/owner/repo.git" required>
      </div>
      <div class="field">
        <label for="project_id">Project ID (optional — defaults to repository name)</label>
        <input id="project_id" type="text" name="project_id" value="{{.ProjectID}}" placeholder="e.g. my-service">
      </div>
      <div class="field">
        <label for="name">Display Name (optional)</label>
        <input id="name" type="text" name="name" value="{{.Name}}" placeholder="e.g. My Service">
      </div>
      <div class="field">
        <label for="target_branch">Target Branch</label>
        <input id="target_branch" type="text" name="target_branch" value="{{.TargetBranch}}" placeholder="main">
      </div>
      <div class="actions">
        <button class="primary" type="submit">Clone &amp; Register</button>
        <a href="{{$.BasePath}}/">Cancel</a>
      </div>
    </form>
  </section>
</main>
</body>
</html>
{{end}}
`
