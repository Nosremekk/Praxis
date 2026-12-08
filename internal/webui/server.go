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
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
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
	csrfCookieName        = "praxis_csrf"
	cspHeaderValue        = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'"
	defaultProjectsDir    = "/var/lib/praxis/projects"
	gitOpTimeout          = 2 * time.Minute
	antigravityProviderID = "antigravity-cli"
	defaultQuotaMaxAge    = 15 * time.Minute
)

var safeSlugPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// ServerOptions configures the Praxis WebUI HTTP server.
type ServerOptions struct {
	ListenAddr         string
	BasePath           string
	ProjectsRootDir    string
	AllowFileGitRemote bool
	DBPath             string
	AppPaths           config.AppPaths
	DefaultApprover    string
	ApprovalLedgerPath string
	Now                func() time.Time
	QuotaObserver      provider.QuotaObserver
	DiskProbePath      string
	DiskStatFunc       func(string) (DiskStats, error)
}

// Server serves the Praxis WebUI dashboard and task approval endpoints.
type Server struct {
	opts       ServerOptions
	listenAddr string
	basePath   string
	mux        *http.ServeMux
	tmpl       *template.Template
	now        func() time.Time
	diskStatFn func(string) (DiskStats, error)
}

// DiskStats holds deterministic filesystem capacity measurements in bytes.
type DiskStats struct {
	TotalBytes uint64
	FreeBytes  uint64
	UsedBytes  uint64
}

type quotaWindowSummary struct {
	Label            string
	Available        bool
	Disabled         bool
	Exhausted        bool
	Stale            bool
	RemainingText    string
	RemainingPercent float64
	BarWidthPct      int
	StateBadge       string
	BadgeClass       string
	ResetAtText      string
}

type quotaGroupRow struct {
	GroupName string
	Window5h  quotaWindowSummary
	Weekly    quotaWindowSummary
}

type quotaCardView struct {
	ProviderID     string
	StateBadge     string
	BadgeClass     string
	ObservedAtText string
	Window5h       quotaWindowSummary
	Weekly         quotaWindowSummary
	Groups         []quotaGroupRow
	CanRefresh     bool
}

type diskCardView struct {
	Path        string
	Available   bool
	StateBadge  string
	BadgeClass  string
	TotalText   string
	UsedText    string
	FreeText    string
	UsedPctText string
	FreePctText string
	BarWidthPct int
	Error       string
}

type diffLine struct {
	Class string
	Text  string
}

type projectSummary struct {
	project.Project
	LocalCopyPresent bool
}

type dashboardData struct {
	Projects      []projectSummary
	ProjectsRoot  string
	Tasks         []task.Task
	AwaitingCount int
	Schedule      scheduler.ScheduleConfig
	WindowEval    scheduler.WindowEvaluation
	Quota         quotaCardView
	Disk          diskCardView
	Notice        string
	BasePath      string
	CSRFToken     string
}

type taskDetailData struct {
	Task      task.Task
	Project   project.Project
	CanPush   bool
	Events    any
	DiffLines []diffLine
	Notice    string
	BasePath  string
	CSRFToken string
}

type projectImportFormData struct {
	RepoURL      string
	ProjectID    string
	Name         string
	TargetBranch string
	ProjectsRoot string
	Error        string
	BasePath     string
	CSRFToken    string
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

	diskStatFn := opts.DiskStatFunc
	if diskStatFn == nil {
		diskStatFn = readLocalDiskStats
	}

	s := &Server{
		opts:       opts,
		listenAddr: addr,
		basePath:   normalizeBasePath(opts.BasePath),
		mux:        http.NewServeMux(),
		tmpl:       tmpl,
		now:        nowFn,
		diskStatFn: diskStatFn,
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
	s.mux.HandleFunc("GET "+s.path("/projects/import"), s.handleProjectImportForm)
	s.mux.HandleFunc("POST "+s.path("/projects/import"), s.requireCSRF(s.handleProjectImport))
	s.mux.HandleFunc("POST "+s.path("/projects/{id}/push"), s.requireCSRF(s.handleProjectPush))
	s.mux.HandleFunc("POST "+s.path("/projects/{id}/cleanup"), s.requireCSRF(s.handleProjectCleanup))
	s.mux.HandleFunc("GET "+s.path("/objectives/new"), s.handleObjectiveNew)
	s.mux.HandleFunc("POST "+s.path("/objectives/refine"), s.requireCSRF(s.handleObjectiveRefine))
	s.mux.HandleFunc("POST "+s.path("/objectives/enqueue"), s.requireCSRF(s.handleObjectiveEnqueue))
	s.mux.HandleFunc("GET "+s.path("/tasks/{id}"), s.handleTaskDetail)
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/promote"), s.requireCSRF(s.handleTaskPromote))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/push"), s.requireCSRF(s.handleTaskPush))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/reject"), s.requireCSRF(s.handleTaskReject))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/cancel"), s.requireCSRF(s.handleTaskCancel))
	s.mux.HandleFunc("POST "+s.path("/tasks/{id}/retry"), s.requireCSRF(s.handleTaskRetry))
	s.mux.HandleFunc("POST "+s.path("/schedule/toggle"), s.requireCSRF(s.handleScheduleToggle))
	s.mux.HandleFunc("POST "+s.path("/quota/refresh"), s.requireCSRF(s.handleQuotaRefresh))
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

	summaries := make([]projectSummary, 0, len(projects))
	for _, p := range projects {
		info, statErr := os.Stat(p.RootPath)
		summaries = append(summaries, projectSummary{
			Project:          p,
			LocalCopyPresent: statErr == nil && info.IsDir(),
		})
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

	now := s.now()
	quotaObs, _ := store.LatestQuotaObservations(r.Context(), antigravityProviderID)
	quotaSnaps, _ := store.ListProviderSnapshots(r.Context(), antigravityProviderID, "quota", 1)

	data := dashboardData{
		Projects:      summaries,
		ProjectsRoot:  s.projectsRootDir(),
		Tasks:         tasks,
		AwaitingCount: awaiting,
		Schedule:      schedCfg,
		WindowEval:    schedCfg.EvaluateWindow(now, 0),
		Quota:         s.buildQuotaCardView(now, quotaObs, quotaSnaps),
		Disk:          s.buildDiskCardView(schedCfg.Resources.MinFreeDiskMB),
		Notice:        strings.TrimSpace(r.URL.Query().Get("notice")),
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

	proj, projErr := store.GetProject(r.Context(), t.ProjectID)
	canPush := false
	if projErr == nil && proj.GitRepo && t.State == task.StateSucceeded {
		if info, statErr := os.Stat(proj.RootPath); statErr == nil && info.IsDir() {
			canPush = true
		}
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
		Project:   proj,
		CanPush:   canPush,
		Events:    events,
		DiffLines: parseDiffLines(s.loadTaskDiff(&t)),
		Notice:    strings.TrimSpace(r.URL.Query().Get("notice")),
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

	allProjects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}
	projects := filterActiveProjects(allProjects)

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

	allProjects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}
	projects := filterActiveProjects(allProjects)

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

	if proj, err := store.GetProject(r.Context(), projectID); err != nil || !proj.Active {
		if err != nil {
			data.Error = fmt.Sprintf("Project not found: %v", err)
		} else {
			data.Error = fmt.Sprintf("Project %q is inactive (re-import repository before creating objectives).", projectID)
		}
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

	allProjects, err := store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list projects: %v", err), http.StatusInternalServerError)
		return
	}
	projects := filterActiveProjects(allProjects)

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

	if proj, err := store.GetProject(r.Context(), projectID); err != nil || !proj.Active {
		if err != nil {
			data.Error = fmt.Sprintf("Project not found: %v", err)
		} else {
			data.Error = fmt.Sprintf("Project %q is inactive (re-import repository before creating objectives).", projectID)
		}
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

func filterActiveProjects(projects []project.Project) []project.Project {
	out := make([]project.Project, 0, len(projects))
	for _, p := range projects {
		if p.Active {
			out = append(out, p)
		}
	}
	return out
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

func (s *Server) projectsRootDir() string {
	dir := strings.TrimSpace(s.opts.ProjectsRootDir)
	if dir == "" {
		return defaultProjectsDir
	}
	return filepath.Clean(dir)
}

func (s *Server) handleProjectImportForm(w http.ResponseWriter, r *http.Request) {
	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	data := projectImportFormData{
		TargetBranch: "main",
		ProjectsRoot: s.projectsRootDir(),
		BasePath:     s.basePath,
		CSRFToken:    token,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "project_import", data); err != nil {
		http.Error(w, fmt.Sprintf("render project import: %v", err), http.StatusInternalServerError)
	}
}

func (s *Server) handleProjectImport(w http.ResponseWriter, r *http.Request) {
	token, err := s.ensureCSRFCookie(w, r)
	if err != nil {
		http.Error(w, "failed to generate csrf token", http.StatusInternalServerError)
		return
	}

	repoURL := strings.TrimSpace(r.FormValue("repo_url"))
	projectID := strings.TrimSpace(r.FormValue("project_id"))
	name := strings.TrimSpace(r.FormValue("name"))
	branch := strings.TrimSpace(r.FormValue("target_branch"))
	if branch == "" {
		branch = "main"
	}

	renderErr := func(status int, msg string) {
		data := projectImportFormData{
			RepoURL:      repoURL,
			ProjectID:    projectID,
			Name:         name,
			TargetBranch: branch,
			ProjectsRoot: s.projectsRootDir(),
			Error:        msg,
			BasePath:     s.basePath,
			CSRFToken:    token,
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_ = s.tmpl.ExecuteTemplate(w, "project_import", data)
	}

	cleanURL, derivedSlug, err := normalizeGitHubCloneURL(repoURL, s.opts.AllowFileGitRemote)
	if err != nil {
		renderErr(http.StatusBadRequest, err.Error())
		return
	}

	if projectID == "" {
		projectID = derivedSlug
	}
	if !isSafeSlug(projectID) {
		renderErr(http.StatusBadRequest, "Project ID must contain only letters, digits, '.', '_', or '-'.")
		return
	}
	if !isSafeSlug(branch) && !isSafeBranchRef(branch) {
		renderErr(http.StatusBadRequest, "Invalid target branch name.")
		return
	}
	if name == "" {
		name = projectID
	}

	rootBase, err := filepath.Abs(s.projectsRootDir())
	if err != nil {
		renderErr(http.StatusInternalServerError, fmt.Sprintf("Resolve projects root: %v", err))
		return
	}
	if err := os.MkdirAll(rootBase, 0o755); err != nil {
		renderErr(http.StatusInternalServerError, fmt.Sprintf("Create projects root: %v", err))
		return
	}
	realBase, err := filepath.EvalSymlinks(rootBase)
	if err != nil {
		renderErr(http.StatusInternalServerError, fmt.Sprintf("Resolve projects root symlink: %v", err))
		return
	}

	destDir := filepath.Join(realBase, projectID)
	if !isStrictChildPath(realBase, destDir) {
		renderErr(http.StatusBadRequest, "Target path escapes managed projects directory.")
		return
	}

	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	existing, existingErr := store.GetProject(r.Context(), projectID)
	if existingErr == nil {
		if _, statErr := os.Stat(existing.RootPath); statErr == nil {
			renderErr(http.StatusConflict, fmt.Sprintf("Project %q already exists with an active local copy.", projectID))
			return
		}
	}

	if _, statErr := os.Lstat(destDir); statErr == nil {
		renderErr(http.StatusConflict, fmt.Sprintf("Destination directory %q already exists.", destDir))
		return
	}

	cloneArgs := []string{"clone", "--origin", "origin", "--branch", branch, "--", cleanURL, destDir}
	if _, err := runGitCommand(r.Context(), realBase, cloneArgs...); err != nil {
		_ = os.RemoveAll(destDir)
		renderErr(http.StatusBadRequest, fmt.Sprintf("git clone failed: %v", err))
		return
	}

	now := s.now()
	if existingErr == nil {
		existing.Name = name
		existing.RootPath = destDir
		existing.TargetBranch = branch
		existing.Active = true
		existing.GitRepo = true
		existing.UpdatedAt = now
		if err := store.UpdateProject(r.Context(), existing); err != nil {
			_ = os.RemoveAll(destDir)
			renderErr(http.StatusBadRequest, fmt.Sprintf("Update project: %v", err))
			return
		}
	} else {
		proj := project.Project{
			ID:           projectID,
			Name:         name,
			RootPath:     destDir,
			TargetBranch: branch,
			Active:       true,
			MaxAuthLevel: task.AuthLevelDevLocal,
			GitRepo:      true,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := store.CreateProject(r.Context(), proj); err != nil {
			_ = os.RemoveAll(destDir)
			renderErr(http.StatusBadRequest, fmt.Sprintf("Register project: %v", err))
			return
		}
	}

	http.Redirect(w, r, s.path("/?notice="+url.QueryEscape("Repository imported: "+projectID)), http.StatusSeeOther)
}

func (s *Server) handleTaskPush(w http.ResponseWriter, r *http.Request) {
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
	if t.State != task.StateSucceeded {
		http.Error(w, "git push requires task to be promoted (state=succeeded)", http.StatusConflict)
		return
	}

	proj, err := store.GetProject(r.Context(), t.ProjectID)
	if err != nil {
		http.Error(w, fmt.Sprintf("project not found: %v", err), http.StatusNotFound)
		return
	}

	branch, err := s.pushProjectOrigin(r.Context(), store, proj, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	_ = store.RecordEvent(r.Context(), t.ID, "git_pushed", fmt.Sprintf("pushed %s to origin via webui", branch))
	http.Redirect(w, r, s.path("/tasks/"+url.PathEscape(id)+"?notice="+url.QueryEscape("Pushed "+branch+" to origin")), http.StatusSeeOther)
}

func (s *Server) handleProjectPush(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	proj, err := store.GetProject(r.Context(), projectID)
	if err != nil {
		http.Error(w, fmt.Sprintf("project not found: %v", err), http.StatusNotFound)
		return
	}

	branch, err := s.pushProjectOrigin(r.Context(), store, proj, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	http.Redirect(w, r, s.path("/?notice="+url.QueryEscape("Pushed "+proj.ID+" ("+branch+") to origin")), http.StatusSeeOther)
}

func (s *Server) pushProjectOrigin(ctx context.Context, store *storage.SQLiteStore, proj project.Project, skipTaskCheck bool) (string, error) {
	if !proj.GitRepo {
		return "", fmt.Errorf("project %q is not a git repository", proj.ID)
	}
	info, err := os.Stat(proj.RootPath)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("local repository copy for %q is not present on VPS", proj.ID)
	}

	if !skipTaskCheck {
		tasks, err := store.List(ctx)
		if err != nil {
			return "", fmt.Errorf("list tasks: %w", err)
		}
		hasPromoted := false
		for _, t := range tasks {
			if t.ProjectID == proj.ID && t.State == task.StateSucceeded {
				hasPromoted = true
				break
			}
		}
		if !hasPromoted {
			return "", fmt.Errorf("push blocked: project %q has no promoted (succeeded) tasks", proj.ID)
		}
	}

	porcelain, err := runGitCommand(ctx, proj.RootPath, "status", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("inspect repository status: %w", err)
	}
	if strings.TrimSpace(porcelain) != "" {
		return "", fmt.Errorf("push blocked: working tree has uncommitted changes")
	}

	if _, err := runGitCommand(ctx, proj.RootPath, "remote", "get-url", "origin"); err != nil {
		return "", fmt.Errorf("origin remote not configured: %w", err)
	}

	branch := strings.TrimSpace(proj.TargetBranch)
	if branch == "" {
		branch = "main"
	}
	if !isSafeSlug(branch) && !isSafeBranchRef(branch) {
		return "", fmt.Errorf("unsafe target branch %q", branch)
	}

	refspec := fmt.Sprintf("HEAD:refs/heads/%s", branch)
	if _, err := runGitCommand(ctx, proj.RootPath, "push", "origin", refspec); err != nil {
		return "", fmt.Errorf("git push origin failed: %w", err)
	}
	return branch, nil
}

func (s *Server) handleProjectCleanup(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	proj, err := store.GetProject(r.Context(), projectID)
	if err != nil {
		http.Error(w, fmt.Sprintf("project not found: %v", err), http.StatusNotFound)
		return
	}

	rootBase, err := filepath.Abs(s.projectsRootDir())
	if err != nil {
		http.Error(w, fmt.Sprintf("resolve projects root: %v", err), http.StatusInternalServerError)
		return
	}
	realBase := filepath.Clean(rootBase)
	if resolved, evalErr := filepath.EvalSymlinks(rootBase); evalErr == nil {
		realBase = resolved
	}

	targetPath := filepath.Clean(proj.RootPath)
	if resolvedTarget, evalErr := filepath.EvalSymlinks(targetPath); evalErr == nil {
		targetPath = resolvedTarget
	}
	if !isStrictChildPath(realBase, targetPath) {
		http.Error(w, fmt.Sprintf("cleanup refused: project path %q is outside managed projects directory %q", proj.RootPath, realBase), http.StatusForbidden)
		return
	}

	tasks, err := store.List(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list tasks: %v", err), http.StatusInternalServerError)
		return
	}
	for _, t := range tasks {
		if t.ProjectID != proj.ID {
			continue
		}
		if t.State == task.StateRunning || t.State == task.StateAwaitingApproval || t.State == task.StateReady {
			http.Error(w, fmt.Sprintf("cleanup blocked: task %q is still in state %s", t.ID, t.State), http.StatusConflict)
			return
		}
	}

	if info, statErr := os.Stat(targetPath); statErr == nil && info.IsDir() {
		porcelain, gitErr := runGitCommand(r.Context(), targetPath, "status", "--porcelain")
		if gitErr != nil {
			http.Error(w, fmt.Sprintf("cleanup blocked: cannot verify clean git status: %v", gitErr), http.StatusConflict)
			return
		}
		if strings.TrimSpace(porcelain) != "" {
			http.Error(w, "cleanup blocked: repository has uncommitted changes", http.StatusConflict)
			return
		}

		branch := strings.TrimSpace(proj.TargetBranch)
		if branch == "" {
			branch = "main"
		}
		if _, revErr := runGitCommand(r.Context(), targetPath, "rev-parse", "--verify", "refs/remotes/origin/"+branch); revErr == nil {
			unpushed, logErr := runGitCommand(r.Context(), targetPath, "rev-list", "refs/remotes/origin/"+branch+"..HEAD")
			if logErr == nil && strings.TrimSpace(unpushed) != "" {
				http.Error(w, "cleanup blocked: local commits have not been pushed to origin", http.StatusConflict)
				return
			}
		}

		// Mark project inactive before removing directory because UpdateProject validates RootPath existence.
		if proj.Active {
			proj.Active = false
			proj.UpdatedAt = s.now()
			if err := store.UpdateProject(r.Context(), proj); err != nil {
				http.Error(w, fmt.Sprintf("deactivate project before cleanup: %v", err), http.StatusInternalServerError)
				return
			}
		}

		if err := os.RemoveAll(targetPath); err != nil {
			http.Error(w, fmt.Sprintf("remove local copy: %v", err), http.StatusInternalServerError)
			return
		}
	}

	if wtBase := strings.TrimSpace(s.opts.AppPaths.WorktreesDir); wtBase != "" && isSafeSlug(proj.ID) {
		if absWT, wtErr := filepath.Abs(wtBase); wtErr == nil {
			projWT := filepath.Join(absWT, proj.ID)
			if isStrictChildPath(absWT, projWT) {
				_ = os.RemoveAll(projWT)
			}
		}
	}

	http.Redirect(w, r, s.path("/?notice="+url.QueryEscape("Local copy cleaned: "+proj.ID)), http.StatusSeeOther)
}

func normalizeGitHubCloneURL(raw string, allowFileRemote bool) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("Repository URL or owner/repo is required.")
	}
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return "", "", errors.New("Invalid repository URL.")
	}

	if allowFileRemote && (strings.HasPrefix(trimmed, "file://") || filepath.IsAbs(trimmed)) {
		localPath := strings.TrimPrefix(trimmed, "file://")
		base := strings.TrimSuffix(filepath.Base(filepath.Clean(localPath)), ".git")
		if !isSafeSlug(base) {
			return "", "", errors.New("Cannot derive safe project slug from local repository path.")
		}
		return trimmed, strings.ToLower(base), nil
	}

	if strings.HasPrefix(trimmed, "git@github.com:") {
		pathPart := strings.TrimPrefix(trimmed, "git@github.com:")
		owner, repo, err := splitGitHubOwnerRepo(pathPart)
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("git@github.com:%s/%s.git", owner, repo), strings.ToLower(repo), nil
	}

	if !strings.Contains(trimmed, "://") && strings.Count(trimmed, "/") == 1 && !strings.Contains(trimmed, ":") {
		owner, repo, err := splitGitHubOwnerRepo(trimmed)
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("https://github.com/%s/%s.git", owner, repo), strings.ToLower(repo), nil
	}

	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") {
		return "", "", errors.New("Only https://github.com/<owner>/<repo>, git@github.com:<owner>/<repo>, or <owner>/<repo> are supported.")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("Repository URL must not embed credentials, query parameters, or fragments.")
	}
	owner, repo, err := splitGitHubOwnerRepo(strings.TrimPrefix(u.Path, "/"))
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("https://github.com/%s/%s.git", owner, repo), strings.ToLower(repo), nil
}

func splitGitHubOwnerRepo(rawPath string) (string, string, error) {
	cleaned := strings.Trim(rawPath, "/")
	cleaned = strings.TrimSuffix(cleaned, ".git")
	parts := strings.Split(cleaned, "/")
	if len(parts) != 2 {
		return "", "", errors.New("GitHub repository must follow <owner>/<repo>.")
	}
	owner, repo := parts[0], parts[1]
	if !isSafeSlug(owner) || !isSafeSlug(repo) {
		return "", "", errors.New("Invalid GitHub owner or repository name.")
	}
	return owner, repo, nil
}

func isSafeSlug(s string) bool {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, "-") || strings.Contains(s, "..") {
		return false
	}
	return safeSlugPattern.MatchString(s)
}

func isSafeBranchRef(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") ||
		strings.Contains(s, "..") || strings.Contains(s, "//") || strings.HasSuffix(s, ".lock") {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if !isSafeSlug(part) {
			return false
		}
	}
	return true
}

func isStrictChildPath(baseDir, targetPath string) bool {
	cleanBase := filepath.Clean(baseDir)
	cleanTarget := filepath.Clean(targetPath)
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func runGitCommand(parentCtx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parentCtx, gitOpTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(minimalGitEnv(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func minimalGitEnv() []string {
	allowedKeys := []string{"PATH", "HOME", "USER", "LOGNAME", "SSH_AUTH_SOCK", "LANG", "LC_ALL", "GIT_SSH_COMMAND"}
	env := make([]string, 0, len(allowedKeys)+1)
	for _, k := range allowedKeys {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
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

func (s *Server) handleQuotaRefresh(w http.ResponseWriter, r *http.Request) {
	obs := s.opts.QuotaObserver
	if obs == nil {
		obs = provider.NewAntigravityCLIProvider(provider.DefaultSafeAntigravityCLIConfig(nil))
	}

	store, err := s.openStore(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("open store: %v", err), http.StatusInternalServerError)
		return
	}
	defer store.Close()

	snap, obsErr := obs.ObserveQuota(r.Context())
	if strings.TrimSpace(snap.ProviderID) == "" {
		snap.ProviderID = antigravityProviderID
	}
	if snap.ObservedAt.IsZero() {
		snap.ObservedAt = s.now().UTC()
	}
	if snap.ParseStatus == "" {
		if obsErr != nil {
			snap.ParseStatus = "error"
		} else {
			snap.ParseStatus = "incompatible"
		}
	}
	if err := store.SaveQuotaSnapshot(r.Context(), snap); err != nil {
		http.Error(w, fmt.Sprintf("save quota snapshot: %v", err), http.StatusInternalServerError)
		return
	}

	notice := fmt.Sprintf("Quota refreshed (%s: %d buckets)", snap.ProviderID, len(snap.Buckets))
	if obsErr != nil {
		notice = fmt.Sprintf("Quota refresh recorded status=%s", snap.ParseStatus)
	} else if snap.ParseStatus != "ok" {
		notice = fmt.Sprintf("Quota refresh status: %s", snap.ParseStatus)
	}
	http.Redirect(w, r, s.path("/?notice="+url.QueryEscape(notice)), http.StatusSeeOther)
}

func classifyQuotaWindowKind(window, bucketID string) string {
	for _, candidate := range []string{window, bucketID} {
		w := strings.ToLower(strings.TrimSpace(candidate))
		if w == "" {
			continue
		}
		switch {
		case w == "5h" || strings.Contains(w, "5h") || strings.Contains(w, "5-hour") ||
			strings.Contains(w, "5_hour") || strings.Contains(w, "5hour") || strings.Contains(w, "five_hour"):
			return "5h"
		case w == "weekly" || w == "7d" || w == "week" || strings.Contains(w, "week") || strings.Contains(w, "7d"):
			return "weekly"
		}
	}
	return ""
}

func unavailableQuotaWindow(label string) quotaWindowSummary {
	return quotaWindowSummary{
		Label:         label,
		Available:     false,
		RemainingText: "indisponível",
		StateBadge:    "indisponível",
		BadgeClass:    "",
		ResetAtText:   "—",
	}
}

func summarizeSingleQuotaBucket(label string, b provider.QuotaBucketObservation, now time.Time) quotaWindowSummary {
	resetText := "—"
	if b.ResetAt != nil && !b.ResetAt.IsZero() {
		resetText = b.ResetAt.UTC().Format("2006-01-02 15:04 UTC")
	}

	if b.Validity == provider.QuotaValidityIncompatible {
		return quotaWindowSummary{
			Label:         label,
			RemainingText: "incompatível",
			StateBadge:    "incompatible",
			BadgeClass:    "badge-failed",
			ResetAtText:   resetText,
		}
	}

	if b.Disabled {
		return quotaWindowSummary{
			Label:         label,
			Disabled:      true,
			RemainingText: "desativada",
			StateBadge:    "disabled",
			BadgeClass:    "",
			ResetAtText:   resetText,
		}
	}

	if b.RemainingPercent == nil {
		return quotaWindowSummary{
			Label:         label,
			RemainingText: "desconhecido",
			StateBadge:    "desconhecido",
			BadgeClass:    "",
			ResetAtText:   resetText,
		}
	}

	pct := *b.RemainingPercent
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	barPct := int(pct + 0.5)
	stale := b.IsStale(now, defaultQuotaMaxAge) || (b.ResetAt != nil && now.After(*b.ResetAt) && b.ObservedAt.Before(*b.ResetAt))
	exhausted := pct <= 0

	stateBadge := "valid"
	badgeClass := "badge-succeeded"
	switch {
	case exhausted:
		stateBadge = "exhausted"
		badgeClass = "badge-failed"
	case stale:
		stateBadge = "stale"
		badgeClass = "badge-awaiting_approval"
	case pct < 20:
		stateBadge = "low"
		badgeClass = "badge-awaiting_approval"
	}

	return quotaWindowSummary{
		Label:            label,
		Available:        true,
		Exhausted:        exhausted,
		Stale:            stale,
		RemainingText:    fmt.Sprintf("%.1f%%", pct),
		RemainingPercent: pct,
		BarWidthPct:      barPct,
		StateBadge:       stateBadge,
		BadgeClass:       badgeClass,
		ResetAtText:      resetText,
	}
}

func aggregateQuotaWindow(label string, items []quotaWindowSummary) quotaWindowSummary {
	if len(items) == 0 {
		return unavailableQuotaWindow(label)
	}
	var chosen *quotaWindowSummary
	allDisabled := true
	hasIncompatible := false
	for i := range items {
		it := &items[i]
		if !it.Disabled {
			allDisabled = false
		}
		if it.StateBadge == "incompatible" {
			hasIncompatible = true
		}
		if !it.Available {
			continue
		}
		if chosen == nil || it.RemainingPercent < chosen.RemainingPercent {
			chosen = it
		}
	}
	if chosen != nil {
		agg := *chosen
		agg.Label = label
		for _, it := range items {
			if it.Stale && !agg.Exhausted {
				agg.Stale = true
				agg.StateBadge = "stale"
				agg.BadgeClass = "badge-awaiting_approval"
			}
		}
		return agg
	}
	if allDisabled {
		return quotaWindowSummary{
			Label:         label,
			Disabled:      true,
			RemainingText: "desativada",
			StateBadge:    "disabled",
			ResetAtText:   "—",
		}
	}
	if hasIncompatible {
		return quotaWindowSummary{
			Label:         label,
			RemainingText: "incompatível",
			StateBadge:    "incompatible",
			BadgeClass:    "badge-failed",
			ResetAtText:   "—",
		}
	}
	return quotaWindowSummary{
		Label:         label,
		RemainingText: "desconhecido",
		StateBadge:    "desconhecido",
		ResetAtText:   "—",
	}
}

func (s *Server) buildQuotaCardView(now time.Time, obs []provider.QuotaBucketObservation, snaps []storage.ProviderSnapshotRecord) quotaCardView {
	view := quotaCardView{
		ProviderID:     antigravityProviderID,
		StateBadge:     "desconhecido",
		ObservedAtText: "nenhuma observação registrada",
		Window5h:       unavailableQuotaWindow("5h Window"),
		Weekly:         unavailableQuotaWindow("Weekly Window"),
		CanRefresh:     true,
	}

	var latestObs time.Time
	if len(snaps) > 0 && !snaps[0].ObservedAt.IsZero() {
		latestObs = snaps[0].ObservedAt
		if snaps[0].ParseStatus != "ok" && len(obs) == 0 {
			view.StateBadge = snaps[0].ParseStatus
			view.BadgeClass = "badge-failed"
			view.ObservedAtText = latestObs.UTC().Format("2006-01-02 15:04 UTC")
			return view
		}
	}

	if len(obs) == 0 {
		return view
	}

	type groupAcc struct {
		name    string
		win5h   []quotaWindowSummary
		weekly  []quotaWindowSummary
		hasData bool
	}
	groupsMap := make(map[string]*groupAcc)
	var groupOrder []string
	var all5h []quotaWindowSummary
	var allWeekly []quotaWindowSummary

	for _, b := range obs {
		if b.ObservedAt.After(latestObs) {
			latestObs = b.ObservedAt
		}
		gName := strings.TrimSpace(b.QuotaGroup)
		if gName == "" {
			gName = "default"
		}
		acc, exists := groupsMap[gName]
		if !exists {
			acc = &groupAcc{name: gName}
			groupsMap[gName] = acc
			groupOrder = append(groupOrder, gName)
		}
		kind := classifyQuotaWindowKind(b.Window, b.BucketID)
		switch kind {
		case "5h":
			sum := summarizeSingleQuotaBucket("5h", b, now)
			acc.win5h = append(acc.win5h, sum)
			acc.hasData = true
			all5h = append(all5h, sum)
		case "weekly":
			sum := summarizeSingleQuotaBucket("Weekly", b, now)
			acc.weekly = append(acc.weekly, sum)
			acc.hasData = true
			allWeekly = append(allWeekly, sum)
		}
	}

	sort.Strings(groupOrder)
	for _, gName := range groupOrder {
		acc := groupsMap[gName]
		if !acc.hasData {
			continue
		}
		view.Groups = append(view.Groups, quotaGroupRow{
			GroupName: gName,
			Window5h:  aggregateQuotaWindow("5h", acc.win5h),
			Weekly:    aggregateQuotaWindow("Weekly", acc.weekly),
		})
	}

	view.Window5h = aggregateQuotaWindow("5h Window", all5h)
	view.Weekly = aggregateQuotaWindow("Weekly Window", allWeekly)
	if !latestObs.IsZero() {
		view.ObservedAtText = latestObs.UTC().Format("2006-01-02 15:04 UTC")
	}

	switch {
	case view.Window5h.Exhausted || view.Weekly.Exhausted:
		view.StateBadge = "exhausted"
		view.BadgeClass = "badge-failed"
	case view.Window5h.Stale || view.Weekly.Stale:
		view.StateBadge = "stale"
		view.BadgeClass = "badge-awaiting_approval"
	case view.Window5h.Available || view.Weekly.Available:
		view.StateBadge = "observed"
		view.BadgeClass = "badge-succeeded"
	default:
		view.StateBadge = "desconhecido"
		view.BadgeClass = ""
	}
	return view
}

func (s *Server) diskProbeCandidates() []string {
	var raw []string
	if p := strings.TrimSpace(s.opts.DiskProbePath); p != "" {
		raw = append(raw, p)
	}
	if p := strings.TrimSpace(s.opts.ProjectsRootDir); p != "" {
		raw = append(raw, p)
	}
	if p := strings.TrimSpace(s.opts.AppPaths.DataDir); p != "" {
		raw = append(raw, p)
	}
	if p := strings.TrimSpace(s.dbPath()); p != "" {
		raw = append(raw, filepath.Dir(p))
	}
	raw = append(raw, defaultProjectsDir, ".")
	return raw
}

func resolveExistingProbePath(p string) string {
	cur := filepath.Clean(strings.TrimSpace(p))
	if cur == "" {
		return ""
	}
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func readLocalDiskStats(path string) (DiskStats, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskStats{}, err
	}
	if st.Bsize <= 0 {
		return DiskStats{}, fmt.Errorf("invalid filesystem block size %d", st.Bsize)
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	freeAvail := st.Bavail * bsize
	freeAll := st.Bfree * bsize
	var used uint64
	if total >= freeAll {
		used = total - freeAll
	}
	if freeAvail > total {
		freeAvail = total
	}
	return DiskStats{
		TotalBytes: total,
		FreeBytes:  freeAvail,
		UsedBytes:  used,
	}, nil
}

func formatByteSize(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.2f TiB", float64(b)/float64(tib))
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func (s *Server) buildDiskCardView(minFreeMB int64) diskCardView {
	probePath := ""
	if explicit := strings.TrimSpace(s.opts.DiskProbePath); explicit != "" && s.opts.DiskStatFunc != nil {
		probePath = filepath.Clean(explicit)
	} else {
		for _, cand := range s.diskProbeCandidates() {
			if resolved := resolveExistingProbePath(cand); resolved != "" {
				probePath = resolved
				break
			}
		}
	}
	if probePath == "" {
		return diskCardView{
			Path:        "indisponível",
			Available:   false,
			StateBadge:  "indisponível",
			TotalText:   "indisponível",
			UsedText:    "indisponível",
			FreeText:    "indisponível",
			UsedPctText: "—",
			FreePctText: "—",
		}
	}

	st, err := s.diskStatFn(probePath)
	if err != nil || st.TotalBytes == 0 {
		errMsg := "filesystem metrics unavailable"
		if err != nil {
			errMsg = err.Error()
		}
		return diskCardView{
			Path:        probePath,
			Available:   false,
			StateBadge:  "indisponível",
			BadgeClass:  "badge-failed",
			TotalText:   "indisponível",
			UsedText:    "indisponível",
			FreeText:    "indisponível",
			UsedPctText: "—",
			FreePctText: "—",
			Error:       errMsg,
		}
	}

	used := st.UsedBytes
	if used == 0 && st.TotalBytes > st.FreeBytes {
		used = st.TotalBytes - st.FreeBytes
	}
	if used > st.TotalBytes {
		used = st.TotalBytes
	}
	free := st.FreeBytes
	if free > st.TotalBytes {
		free = st.TotalBytes
	}

	usedPct := (float64(used) / float64(st.TotalBytes)) * 100.0
	freePct := (float64(free) / float64(st.TotalBytes)) * 100.0
	barPct := int(usedPct + 0.5)
	if barPct < 0 {
		barPct = 0
	}
	if barPct > 100 {
		barPct = 100
	}

	if minFreeMB <= 0 {
		minFreeMB = 1024
	}
	minFreeBytes := uint64(minFreeMB) * 1024 * 1024

	stateBadge := "healthy"
	badgeClass := "badge-succeeded"
	switch {
	case free < minFreeBytes || usedPct >= 90.0:
		stateBadge = "low_space"
		badgeClass = "badge-failed"
	case usedPct >= 80.0:
		stateBadge = "warning"
		badgeClass = "badge-awaiting_approval"
	}

	return diskCardView{
		Path:        probePath,
		Available:   true,
		StateBadge:  stateBadge,
		BadgeClass:  badgeClass,
		TotalText:   formatByteSize(st.TotalBytes),
		UsedText:    formatByteSize(used),
		FreeText:    formatByteSize(free),
		UsedPctText: fmt.Sprintf("%.1f%%", usedPct),
		FreePctText: fmt.Sprintf("%.1f%%", freePct),
		BarWidthPct: barPct,
	}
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
