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
.muted { color: var(--muted); font-size: 0.85rem; }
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
  <div class="muted">Projects: {{len .Projects}} | Tasks: {{len .Tasks}} | Awaiting Approval: {{.AwaitingCount}}</div>
</header>
<main>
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
      <li><code>{{.CreatedAt}}</code> — <strong>{{.Type}}</strong>: {{.Message}}</li>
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
`
