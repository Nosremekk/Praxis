package webui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/config"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selfcycle"
	"praxis/internal/storage"
	"praxis/internal/task"
)

const (
	csrfCookieName = "praxis_csrf"
	cspHeaderValue = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'"
)

// ServerOptions configures the Praxis WebUI HTTP server.
type ServerOptions struct {
	ListenAddr         string
	BasePath           string
	DBPath             string
	AppPaths           config.AppPaths
	DefaultApprover    string
	ApprovalLedgerPath string
	Now                func() time.Time
}

// Server serves the Praxis WebUI dashboard and task approval endpoints.
type Server struct {
	opts       ServerOptions
	listenAddr string
	basePath   string
	mux        *http.ServeMux
	tmpl       *template.Template
	now        func() time.Time
}

type diffLine struct {
	Class string
	Text  string
}

type dashboardData struct {
	Projects      any
	Tasks         []task.Task
	AwaitingCount int
	Schedule      scheduler.ScheduleConfig
	WindowEval    scheduler.WindowEvaluation
	BasePath      string
	CSRFToken     string
}

type taskDetailData struct {
	Task      task.Task
	Events    any
	DiffLines []diffLine
	BasePath  string
	CSRFToken string
}

type scopeQuestion struct {
	Key         string
	Label       string
	Placeholder string
	Value       string
}

type objectiveFormData struct {
	Projects          []project.Project
	SelectedProjectID string
	Title             string
	Goal              string
	AllowedScope      string
	Constraints       string
	Questions         []scopeQuestion
	Step              string
	Error             string
	BasePath          string
	CSRFToken         string
}

func normalizeBasePath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimRight(p, "/")
}

func (s *Server) path(suffix string) string {
	if s.basePath == "" {
		return suffix
	}
	if suffix == "/" {
		return s.basePath + "/"
	}
	return s.basePath + suffix
}

// NewServer validates the listen address and constructs a configured Server.
func NewServer(opts ServerOptions) (*Server, error) {
	addr, err := ValidatePrivateListenAddr(opts.ListenAddr)
	if err != nil {
		return nil, err
	}

	tmpl, err := template.New("webui").Parse(htmlTemplates)
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	s := &Server{
		opts:       opts,
		listenAddr: addr,
		basePath:   normalizeBasePath(opts.BasePath),
		mux:        http.NewServeMux(),
		tmpl:       tmpl,
		now:        nowFn,
	}
	s.registerRoutes()
	if s.basePath != "" {
		s.mux.HandleFunc("GET "+s.basePath, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, s.basePath+"/", http.StatusMovedPermanently)
		})
	}
	return s, nil
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET "+s.path("/healthz"), s.handleHealthz)
	s.mux.HandleFunc("GET "+s.path("/"), s.handleDashboard)
	s.mux.HandleFunc("GET "+s.path("/objectives/new"), s.handleObjectiveNew)
	s.mux.HandleFunc("POST "+s.path("/objectives/refine"), s.requireCSRF(s.handleObjectiveRefine))
	s.mux.HandleFunc("POST "+s.path("/objectives/enqueue"), s.requireCSRF(s.handleObjectiveEnqueue))
	s.mux.HandleFunc("GET "+s.path("/tasks/{id}"), s.handleTaskDetail)
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/promote"), s.requireCSRF(s.handleTaskPromote))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/reject"), s.requireCSRF(s.handleTaskReject))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/cancel"), s.requireCSRF(s.handleTaskCancel))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/retry"), s.requireCSRF(s.handleTaskRetry))
	s.mux.HandleFunc("POST "+s.path("/schedule/toggle"), s.requireCSRF(s.handleScheduleToggle))
}

// Handler returns the HTTP handler wrapped with security headers.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", cspHeaderValue)
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		s.mux.ServeHTTP(w, r)
	})
}

// ListenAndServe starts the HTTP server on the validated private address and
// shuts down gracefully when ctx is canceled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		return err
	}

	httpSrv := &http.Server{
		Addr:              s.listenAddr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		return <-errCh
	case err := <-errCh:
		return err
	}
}

func (s *Server) dbPath() string {
	if s.opts.DBPath != "" {
		return s.opts.DBPath
	}
	return s.opts.AppPaths.DBPath
}

func (s *Server) openStore(ctx context.Context) (*storage.SQLiteStore, error) {
	return storage.Open(ctx, s.dbPath(), storage.Options{})
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != s.path("/") {
		http.NotFound(w, r)
		return
	}

	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	projects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}

	tasks, err := store.List(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list tasks: %v", err), http.StatusInternalServerError)
		return
	}

	schedCfg, ok, err := store.GetScheduleConfig(r.Context())
	if err != nil || !ok {
		schedCfg = scheduler.DefaultScheduleConfig()
	}

	awaiting := 0
	for _, t := range tasks {
		if t.State == task.StateAwaitingApproval {
			awaiting++
		}
	}

	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	data := dashboardData{
		Projects:      projects,
		Tasks:         tasks,
		AwaitingCount: awaiting,
		Schedule:      schedCfg,
		WindowEval:    schedCfg.EvaluateWindow(s.now(), 0),
		BasePath:      s.basePath,
		CSRFToken:     token,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "dashboard", data); err != nil {
		http.Error(w, fmt.Sprintf("render dashboard: %v", err), http.StatusInternalServerError)
	}
}

func (s *Server) handleTaskDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	t, err := store.Get(r.Context(), id)
	if err != nil {
		http.Error(w, fmt.Sprintf("task not found: %v", err), http.StatusNotFound)
		return
	}

	events, err := store.ListEvents(r.Context(), id)
	if err != nil {
		events = nil
	}

	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	data := taskDetailData{
		Task:      t,
		Events:    events,
		DiffLines: parseDiffLines(s.loadTaskDiff(&t)),
		BasePath:  s.basePath,
		CSRFToken: token,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "task_detail", data); err != nil {
		http.Error(w, fmt.Sprintf("render task detail: %v", err), http.StatusInternalServerError)
	}
}

func (s *Server) handleTaskPromote(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	t, err := store.Get(r.Context(), id)
	if err != nil {
		http.Error(w, fmt.Sprintf("task not found: %v", err), http.StatusNotFound)
		return
	}

	proj, err := store.GetProject(r.Context(), t.ProjectID)
	if err != nil {
		http.Error(w, fmt.Sprintf("project not found: %v", err), http.StatusInternalServerError)
		return
	}

	approver := strings.TrimSpace(r.FormValue("approver"))
	if approver == "" {
		approver = s.opts.DefaultApprover
	}
	if approver == "" {
		approver = "webui-operator"
	}

	ledgerPath := s.opts.ApprovalLedgerPath
	if ledgerPath == "" {
		ledgerPath = s.opts.AppPaths.ApprovalLedgerPath
	}

	evidenceDir := s.taskEvidenceDir(&t)
	req := selfcycle.PromotionRequest{
		TargetRepoDir:      proj.RootPath,
		SourceEvidenceDir:  evidenceDir,
		AllowedScope:       t.Scope,
		Approver:           approver,
		ApprovalLedgerPath: ledgerPath,
		CommitTitle:        t.Title,
		AuthorizePromotion: true,
		Now:                s.now,
	}

	if _, err := selfcycle.PromoteApprovedCandidate(r.Context(), req); err != nil {
		http.Error(w, fmt.Sprintf("promote candidate: %v", err), http.StatusBadRequest)
		return
	}

	if err := task.Transition(&t, task.StateSucceeded, "promoted via webui", s.now()); err != nil {
		http.Error(w, fmt.Sprintf("transition task: %v", err), http.StatusConflict)
		return
	}
	if err := store.Update(r.Context(), t); err != nil {
		http.Error(w, fmt.Sprintf("update task: %v", err), http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, s.path("/tasks/"+url.PathEscape(id)), http.StatusSeeOther)
}

func (s *Server) handleTaskReject(w http.ResponseWriter, r *http.Request) {
	s.transitionTaskHandler(w, r, task.StateFailed, "rejected via webui")
}

func (s *Server) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	s.transitionTaskHandler(w, r, task.StateCanceled, "canceled via webui")
}

func (s *Server) handleTaskRetry(w http.ResponseWriter, r *http.Request) {
	s.transitionTaskHandler(w, r, task.StateReady, "retried via webui")
}

func (s *Server) transitionTaskHandler(w http.ResponseWriter, r *http.Request, next task.State, defaultReason string) {
	id := r.PathValue("id")
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	t, err := store.Get(r.Context(), id)
	if err != nil {
		http.Error(w, fmt.Sprintf("task not found: %v", err), http.StatusNotFound)
		return
	}

	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		reason = defaultReason
	}

	if err := task.Transition(&t, next, reason, s.now()); err != nil {
		http.Error(w, fmt.Sprintf("transition task: %v", err), http.StatusConflict)
		return
	}
	if err := store.Update(r.Context(), t); err != nil {
		http.Error(w, fmt.Sprintf("update task: %v", err), http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, s.path("/tasks/"+url.PathEscape(id)), http.StatusSeeOther)
}

func (s *Server) handleObjectiveNew(w http.ResponseWriter, r *http.Request) {
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	projects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}

	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	selectedID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if selectedID == "" && len(projects) > 0 {
		selectedID = projects[0].ID
	}

	data := objectiveFormData{
		Projects:          projects,
		SelectedProjectID: selectedID,
		Step:              "draft",
		BasePath:          s.basePath,
		CSRFToken:         token,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "objective_new", data); err != nil {
		http.Error(w, fmt.Sprintf("render objective form: %v", err), http.StatusInternalServerError)
	}
}

func (s *Server) handleObjectiveRefine(w http.ResponseWriter, r *http.Request) {
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	projects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}

	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	projectID := strings.TrimSpace(r.FormValue("project_id"))
	title := strings.TrimSpace(r.FormValue("title"))
	goal := strings.TrimSpace(r.FormValue("goal"))
	allowedScope := strings.TrimSpace(r.FormValue("allowed_scope"))
	constraints := strings.TrimSpace(r.FormValue("constraints"))

	data := objectiveFormData{
		Projects:          projects,
		SelectedProjectID: projectID,
		Title:             title,
		Goal:              goal,
		AllowedScope:      allowedScope,
		Constraints:       constraints,
		Step:              "draft",
		BasePath:          s.basePath,
		CSRFToken:         token,
	}

	if projectID == "" || title == "" || goal == "" {
		data.Error = "Project, title, and objective summary are required."
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = s.tmpl.ExecuteTemplate(w, "objective_new", data)
		return
	}

	if _, err := store.GetProject(r.Context(), projectID); err != nil {
		data.Error = fmt.Sprintf("Project not found: %v", err)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = s.tmpl.ExecuteTemplate(w, "objective_new", data)
		return
	}

	data.Step = "refine"
	data.Questions = buildScopeQuestions(allowedScope, constraints, nil)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "objective_new", data); err != nil {
		http.Error(w, fmt.Sprintf("render objective refinement: %v", err), http.StatusInternalServerError)
	}
}

func (s *Server) handleObjectiveEnqueue(w http.ResponseWriter, r *http.Request) {
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	projects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}

	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	projectID := strings.TrimSpace(r.FormValue("project_id"))
	title := strings.TrimSpace(r.FormValue("title"))
	goal := strings.TrimSpace(r.FormValue("goal"))
	allowedScope := strings.TrimSpace(r.FormValue("allowed_scope"))
	constraints := strings.TrimSpace(r.FormValue("constraints"))

	answers := map[string]string{
		"q_target_paths":        strings.TrimSpace(r.FormValue("q_target_paths")),
		"q_excluded_boundaries": strings.TrimSpace(r.FormValue("q_excluded_boundaries")),
		"q_acceptance_checks":   strings.TrimSpace(r.FormValue("q_acceptance_checks")),
	}
	questions := buildScopeQuestions(allowedScope, constraints, answers)

	data := objectiveFormData{
		Projects:          projects,
		SelectedProjectID: projectID,
		Title:             title,
		Goal:              goal,
		AllowedScope:      allowedScope,
		Constraints:       constraints,
		Questions:         questions,
		Step:              "refine",
		BasePath:          s.basePath,
		CSRFToken:         token,
	}

	if projectID == "" || title == "" || goal == "" {
		data.Error = "Project, title, and objective summary are required."
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = s.tmpl.ExecuteTemplate(w, "objective_new", data)
		return
	}

	if _, err := store.GetProject(r.Context(), projectID); err != nil {
		data.Error = fmt.Sprintf("Project not found: %v", err)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = s.tmpl.ExecuteTemplate(w, "objective_new", data)
		return
	}

	effectiveScopeRaw := answers["q_target_paths"]
	if effectiveScopeRaw == "" {
		effectiveScopeRaw = allowedScope
	}
	scopeItems := parseScopeList(effectiveScopeRaw)
	if len(scopeItems) == 0 || answers["q_acceptance_checks"] == "" {
		data.Error = "Target paths/scope and acceptance checks are required before generating and enqueueing the plan."
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = s.tmpl.ExecuteTemplate(w, "objective_new", data)
		return
	}

	taskID, err := s.newObjectiveTaskID()
	if err != nil {
		http.Error(w, "failed to generate task id", http.StatusInternalServerError)
		return
	}

	planObjective, planPrompt := composeRefinedPlan(title, goal, scopeItems, constraints, answers)
	now := s.now()
	newTask := task.Task{
		ID:        taskID,
		ProjectID: projectID,
		Title:     title,
		Objective: planObjective,
		Scope:     scopeItems,
		Kind:      task.KindAgent,
		AgentRequest: &provider.ExecutionRequest{
			Prompt: planPrompt,
		},
		Priority:    task.PriorityNormal,
		AuthLevel:   task.AuthLevelDevLocal,
		State:       task.StateReady,
		MaxAttempts: 3,
		Timeout:     30 * time.Minute,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if err := store.Create(r.Context(), newTask); err != nil {
		http.Error(w, fmt.Sprintf("enqueue task: %v", err), http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, s.path("/tasks/"+url.PathEscape(taskID)), http.StatusSeeOther)
}

func buildScopeQuestions(allowedScope, constraints string, answers map[string]string) []scopeQuestion {
	val := func(key, fallback string) string {
		if answers != nil {
			if v, ok := answers[key]; ok {
				return v
			}
		}
		return fallback
	}
	return []scopeQuestion{
		{
			Key:         "q_target_paths",
			Label:       "1. Allowed files or directories (comma or newline separated)",
			Placeholder: "e.g. internal/webui/, docs/architecture/",
			Value:       val("q_target_paths", allowedScope),
		},
		{
			Key:         "q_excluded_boundaries",
			Label:       "2. Out-of-scope boundaries & invariants to preserve",
			Placeholder: "e.g. Do not modify go.mod, database schema, or public CLI flags",
			Value:       val("q_excluded_boundaries", constraints),
		},
		{
			Key:         "q_acceptance_checks",
			Label:       "3. Verification criteria & acceptance checks",
			Placeholder: "e.g. Unit tests in internal/webui pass; CSRF and BasePath preserved",
			Value:       val("q_acceptance_checks", ""),
		},
	}
}

func parseScopeList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';'
	})
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		trimmed := strings.TrimSpace(f)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func composeRefinedPlan(title, goal string, scope []string, constraints string, answers map[string]string) (string, string) {
	exclusions := strings.TrimSpace(answers["q_excluded_boundaries"])
	if exclusions == "" {
		exclusions = constraints
	}
	if exclusions == "" {
		exclusions = "None specified (strictly adhere to allowed scope)"
	}
	checks := strings.TrimSpace(answers["q_acceptance_checks"])
	scopeJoined := strings.Join(scope, ", ")

	var obj strings.Builder
	obj.WriteString(goal)
	obj.WriteString("\n\nRefined Scope:\n- Allowed Paths: ")
	obj.WriteString(scopeJoined)
	obj.WriteString("\n- Boundaries: ")
	obj.WriteString(exclusions)
	obj.WriteString("\n- Acceptance Checks: ")
	obj.WriteString(checks)

	var prompt strings.Builder
	prompt.WriteString("Objective: ")
	prompt.WriteString(title)
	prompt.WriteString("\n\nSummary:\n")
	prompt.WriteString(goal)
	prompt.WriteString("\n\nExecution Plan:\n")
	prompt.WriteString("1. Inspect and restrict changes strictly to allowed scope: ")
	prompt.WriteString(scopeJoined)
	prompt.WriteString("\n2. Respect boundaries and constraints: ")
	prompt.WriteString(exclusions)
	prompt.WriteString("\n3. Implement the requested changes deterministically and concisely.")
	prompt.WriteString("\n4. Validate against acceptance criteria: ")
	prompt.WriteString(checks)

	return obj.String(), prompt.String()
}

func (s *Server) newObjectiveTaskID() (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("obj-%s-%s", s.now().UTC().Format("20060102-150405"), hex.EncodeToString(buf[:])), nil
}

func (s *Server) handleScheduleToggle(w http.ResponseWriter, r *http.Request) {
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	cfg, ok, err := store.GetScheduleConfig(r.Context())
	if err != nil || !ok {
		cfg = scheduler.DefaultScheduleConfig()
	}

	cfg.Paused = !cfg.Paused
	if cfg.Paused {
		cfg.PauseReason = "paused via webui"
	} else {
		cfg.PauseReason = ""
	}

	if err := store.SaveScheduleConfig(r.Context(), cfg); err != nil {
		http.Error(w, fmt.Sprintf("save schedule config: %v", err), http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, s.path("/"), http.StatusSeeOther)
}

func (s *Server) taskEvidenceDir(t *task.Task) string {
	for _, ref := range t.EvidenceRefs {
		if ref != "" {
			if info, err := os.Stat(ref); err == nil && info.IsDir() {
				return ref
			}
			return filepath.Dir(ref)
		}
	}
	if s.opts.AppPaths.EvidenceDir != "" {
		return filepath.Join(s.opts.AppPaths.EvidenceDir, t.ID)
	}
	return ""
}

func (s *Server) loadTaskDiff(t *task.Task) string {
	dir := s.taskEvidenceDir(t)
	if dir == "" {
		return ""
	}
	for _, name := range []string{"diff.patch", "candidate.diff", "changes.diff"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			return string(data)
		}
	}
	return ""
}

func parseDiffLines(raw string) []diffLine {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	out := make([]diffLine, 0, len(lines))
	for _, line := range lines {
		cls := ""
		switch {
		case strings.HasPrefix(line, "@@"):
			cls = "diff-hunk"
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			cls = "diff-add"
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			cls = "diff-del"
		}
		out = append(out, diffLine{Class: cls, Text: line})
	}
	return out
}

func (s *Server) ensureCSRFCookie(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie(csrfCookieName); err == nil && c.Value != "" {
		return c.Value, nil
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf[:])
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     s.path("/"),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	return token, nil
}

func (s *Server) requireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if secFetchSite := r.Header.Get("Sec-Fetch-Site"); secFetchSite != "" {
			if secFetchSite != "same-origin" && secFetchSite != "none" {
				http.Error(w, "cross-site request blocked", http.StatusForbidden)
				return
			}
		}

		if origin := r.Header.Get("Origin"); origin != "" && origin != "null" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != r.Host {
				http.Error(w, "origin mismatch", http.StatusForbidden)
				return
			}
		}

		cookie, err := r.Cookie(csrfCookieName)
		if err != nil || cookie.Value == "" {
			http.Error(w, "missing csrf cookie", http.StatusForbidden)
			return
		}

		formToken := r.FormValue("csrf_token")
		if formToken == "" {
			http.Error(w, "missing csrf token", http.StatusForbidden)
			return
		}

		if subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(formToken)) != 1 {
			http.Error(w, "invalid csrf token", http.StatusForbidden)
			return
		}

		next(w, r)
	}
}
