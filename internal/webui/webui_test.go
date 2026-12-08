package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/config"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/storage"
	"praxis/internal/task"
)

func setupTestServer(t *testing.T) (*Server, *storage.SQLiteStore, string) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "praxis.db")
	evidenceDir := filepath.Join(tmpDir, "evidence")
	ledgerPath := filepath.Join(tmpDir, "approvals.jsonl")

	ctx := context.Background()
	store, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	srv, err := NewServer(ServerOptions{
		ListenAddr: "127.0.0.1:8080",
		DBPath:     dbPath,
		AppPaths: config.AppPaths{
			DBPath:             dbPath,
			EvidenceDir:        evidenceDir,
			ApprovalLedgerPath: ledgerPath,
		},
		DefaultApprover:    "test-operator",
		ApprovalLedgerPath: ledgerPath,
		Now:                func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	return srv, store, tmpDir
}

func TestDashboardAndTaskDetail(t *testing.T) {
	srv, store, tmpDir := setupTestServer(t)
	ctx := context.Background()

	proj := &project.Project{
		ID:           "proj-1",
		Name:         "Praxis",
		RootPath:     tmpDir,
		TargetBranch: "main",
		Active:       true,
	}
	if err := store.CreateProject(ctx, *proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	evDir := filepath.Join(tmpDir, "evidence", "task-1")
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	diffContent := "@@ -1,2 +1,2 @@\n-old line\n+new line\n"
	if err := os.WriteFile(filepath.Join(evDir, "diff.patch"), []byte(diffContent), 0o644); err != nil {
		t.Fatalf("WriteFile diff.patch: %v", err)
	}

	tsk := &task.Task{
		ID:           "task-1",
		ProjectID:    "proj-1",
		Title:        "Fix widget",
		Objective:    "Update widget behavior",
		Kind:         task.KindAgent,
		AgentRequest: &provider.ExecutionRequest{Prompt: "test"},
		Priority:     task.PriorityCritical,
		AuthLevel:    task.AuthLevelDevLocal,
		State:        task.StateAwaitingApproval,
		MaxAttempts:  3,
		Timeout:      time.Minute,
		EvidenceRefs: []string{evDir},
	}
	if err := store.Create(ctx, *tsk); err != nil {
		t.Fatalf("Create task: %v", err)
	}

	// GET /
	_ = store.Close()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "task-1") || !strings.Contains(body, "highlight-approval") {
		t.Fatalf("dashboard body missing task-1 or highlight-approval")
	}

	// GET /tasks/task-1
	reqDetail := httptest.NewRequest(http.MethodGet, "/tasks/task-1", nil)
	recDetail := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDetail, reqDetail)

	if recDetail.Code != http.StatusOK {
		t.Fatalf("GET /tasks/task-1 status = %d, want 200", recDetail.Code)
	}
	detailBody := recDetail.Body.String()
	if !strings.Contains(detailBody, "diff-add") || !strings.Contains(detailBody, "diff-del") || !strings.Contains(detailBody, "diff-hunk") {
		t.Fatalf("task detail body missing colored diff classes")
	}
}

func TestCSRFBlocking(t *testing.T) {
	srv, _, _ := setupTestServer(t)

	// Missing cookie and token
	req := httptest.NewRequest(http.MethodPost, "/schedule/toggle", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF status = %d, want 403", rec.Code)
	}

	// Cross-site Sec-Fetch-Site
	form := url.Values{"csrf_token": {"abc"}}
	reqCross := httptest.NewRequest(http.MethodPost, "/schedule/toggle", strings.NewReader(form.Encode()))
	reqCross.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCross.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "abc"})
	recCross := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST status = %d, want 403", recCross.Code)
	}
}

func TestPromoteWithValidCSRF(t *testing.T) {
	srv, store, tmpDir := setupTestServer(t)
	ctx := context.Background()

	repoDir := filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("MkdirAll repo: %v", err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile README: %v", err)
	}
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-m", "initial"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	proj := &project.Project{
		ID:           "proj-promote",
		Name:         "Praxis",
		RootPath:     repoDir,
		TargetBranch: "main",
		Active:       true,
		GitRepo:      true,
	}
	if err := store.CreateProject(ctx, *proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	evDir := filepath.Join(tmpDir, "evidence", "task-promote")
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatalf("MkdirAll evDir: %v", err)
	}

	tsk := &task.Task{
		ID:           "task-promote",
		ProjectID:    "proj-promote",
		Title:        "Promote candidate",
		Objective:    "Promote validated candidate",
		Kind:         task.KindAgent,
		AgentRequest: &provider.ExecutionRequest{Prompt: "test"},
		Priority:     task.PriorityCritical,
		AuthLevel:    task.AuthLevelDevLocal,
		State:        task.StateAwaitingApproval,
		MaxAttempts:  3,
		Timeout:      time.Minute,
		EvidenceRefs: []string{evDir},
	}
	if err := store.Create(ctx, *tsk); err != nil {
		t.Fatalf("Create task: %v", err)
	}

	_ = store.Close()
	// Fetch CSRF token from GET /tasks/task-promote
	getReq := httptest.NewRequest(http.MethodGet, "/tasks/task-promote", nil)
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /tasks/task-promote status = %d, want 200: %s", getRec.Code, getRec.Body.String())
	}

	var csrfCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatalf("expected non-empty %s cookie", csrfCookieName)
	}

	form := url.Values{"csrf_token": {csrfCookie.Value}}
	postReq := httptest.NewRequest(http.MethodPost, "/tasks/task-promote/promote", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Sec-Fetch-Site", "same-origin")
	postReq.AddCookie(csrfCookie)
	postRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusSeeOther && postRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /tasks/task-promote/promote unexpected status = %d: %s", postRec.Code, postRec.Body.String())
	}
}

func TestObjectiveCreationRefinementFlowWithBasePath(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "praxis.db")
	evidenceDir := filepath.Join(tmpDir, "evidence")
	ledgerPath := filepath.Join(tmpDir, "approvals.jsonl")

	ctx := context.Background()
	store, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}

	proj := project.Project{
		ID:           "proj-praxis",
		Name:         "Praxis Core",
		RootPath:     tmpDir,
		TargetBranch: "main",
		Active:       true,
	}
	if err := store.CreateProject(ctx, proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	_ = store.Close()

	srv, err := NewServer(ServerOptions{
		ListenAddr: "127.0.0.1:8080",
		BasePath:   "/praxis",
		DBPath:     dbPath,
		AppPaths: config.AppPaths{
			DBPath:             dbPath,
			EvidenceDir:        evidenceDir,
			ApprovalLedgerPath: ledgerPath,
		},
		DefaultApprover:    "test-operator",
		ApprovalLedgerPath: ledgerPath,
		Now:                func() time.Time { return time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// 1. GET /praxis/ should expose link to /praxis/objectives/new
	dashReq := httptest.NewRequest(http.MethodGet, "/praxis/", nil)
	dashRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dashRec, dashReq)
	if dashRec.Code != http.StatusOK {
		t.Fatalf("GET /praxis/ status = %d, want 200", dashRec.Code)
	}
	if !strings.Contains(dashRec.Body.String(), "/praxis/objectives/new") {
		t.Fatalf("dashboard missing /praxis/objectives/new link")
	}

	// 2. GET /praxis/objectives/new renders draft form and issues CSRF cookie scoped to basePath
	newReq := httptest.NewRequest(http.MethodGet, "/praxis/objectives/new", nil)
	newRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(newRec, newReq)
	if newRec.Code != http.StatusOK {
		t.Fatalf("GET /praxis/objectives/new status = %d, want 200: %s", newRec.Code, newRec.Body.String())
	}
	if !strings.Contains(newRec.Body.String(), "/praxis/objectives/refine") {
		t.Fatalf("draft page missing form action /praxis/objectives/refine")
	}

	var csrfCookie *http.Cookie
	for _, c := range newRec.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatalf("expected non-empty %s cookie", csrfCookieName)
	}
	if csrfCookie.Path != "/praxis/" {
		t.Fatalf("csrf cookie path = %q, want /praxis/", csrfCookie.Path)
	}

	// 3. POST /praxis/objectives/refine without CSRF must be blocked (403)
	unauthRefine := httptest.NewRequest(http.MethodPost, "/praxis/objectives/refine", nil)
	unauthRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unauthRec, unauthRefine)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("POST /praxis/objectives/refine without CSRF status = %d, want 403", unauthRec.Code)
	}

	// 4. POST /praxis/objectives/refine with valid CSRF renders Step 2 scope refinement questions without enqueueing yet
	refineForm := url.Values{
		"csrf_token":    {csrfCookie.Value},
		"project_id":    {"proj-praxis"},
		"title":         {"Refine WebUI objective flow"},
		"goal":          {"Add structured scope refinement before plan enqueue"},
		"allowed_scope": {"internal/webui/"},
		"constraints":   {"No chatbot UI, preserve CSRF"},
	}
	refineReq := httptest.NewRequest(http.MethodPost, "/praxis/objectives/refine", strings.NewReader(refineForm.Encode()))
	refineReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refineReq.Header.Set("Sec-Fetch-Site", "same-origin")
	refineReq.AddCookie(csrfCookie)
	refineRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(refineRec, refineReq)
	if refineRec.Code != http.StatusOK {
		t.Fatalf("POST /praxis/objectives/refine status = %d, want 200: %s", refineRec.Code, refineRec.Body.String())
	}
	refineBody := refineRec.Body.String()
	for _, expected := range []string{
		"/praxis/objectives/enqueue",
		"q_target_paths",
		"q_excluded_boundaries",
		"q_acceptance_checks",
		"internal/webui/",
	} {
		if !strings.Contains(refineBody, expected) {
			t.Fatalf("refinement step missing %q", expected)
		}
	}

	// Verify no task was enqueued prematurely during refinement step
	verifyStore, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open verify: %v", err)
	}
	preTasks, err := verifyStore.List(ctx)
	_ = verifyStore.Close()
	if err != nil {
		t.Fatalf("List preTasks: %v", err)
	}
	if len(preTasks) != 0 {
		t.Fatalf("expected 0 tasks before enqueue, got %d", len(preTasks))
	}

	// 5. POST /praxis/objectives/enqueue missing acceptance checks returns 400 and stays on refinement step
	incompleteForm := url.Values{
		"csrf_token":            {csrfCookie.Value},
		"project_id":            {"proj-praxis"},
		"title":                 {"Refine WebUI objective flow"},
		"goal":                  {"Add structured scope refinement before plan enqueue"},
		"q_target_paths":        {"internal/webui/server.go, internal/webui/templates.go"},
		"q_excluded_boundaries": {"Do not touch go.mod"},
		"q_acceptance_checks":   {""},
	}
	incReq := httptest.NewRequest(http.MethodPost, "/praxis/objectives/enqueue", strings.NewReader(incompleteForm.Encode()))
	incReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	incReq.Header.Set("Sec-Fetch-Site", "same-origin")
	incReq.AddCookie(csrfCookie)
	incRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(incRec, incReq)
	if incRec.Code != http.StatusBadRequest {
		t.Fatalf("incomplete enqueue status = %d, want 400", incRec.Code)
	}

	// 6. POST /praxis/objectives/enqueue with complete refinement answers generates and enqueues ready task
	enqueueForm := url.Values{
		"csrf_token":            {csrfCookie.Value},
		"project_id":            {"proj-praxis"},
		"title":                 {"Refine WebUI objective flow"},
		"goal":                  {"Add structured scope refinement before plan enqueue"},
		"q_target_paths":        {"internal/webui/server.go, internal/webui/templates.go\ninternal/webui/webui_test.go"},
		"q_excluded_boundaries": {"Do not touch go.mod or external packages"},
		"q_acceptance_checks":   {"All internal/webui unit tests pass with CSRF and BasePath"},
	}
	enqReq := httptest.NewRequest(http.MethodPost, "/praxis/objectives/enqueue", strings.NewReader(enqueueForm.Encode()))
	enqReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	enqReq.Header.Set("Sec-Fetch-Site", "same-origin")
	enqReq.AddCookie(csrfCookie)
	enqRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(enqRec, enqReq)
	if enqRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /praxis/objectives/enqueue status = %d, want 303: %s", enqRec.Code, enqRec.Body.String())
	}

	loc := enqRec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/praxis/tasks/obj-") {
		t.Fatalf("redirect Location = %q, want prefix /praxis/tasks/obj-", loc)
	}

	finalStore, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open final: %v", err)
	}
	defer finalStore.Close()

	tasks, err := finalStore.List(ctx)
	if err != nil {
		t.Fatalf("List tasks: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 enqueued task, got %d", len(tasks))
	}
	created := tasks[0]
	if created.State != task.StateReady {
		t.Fatalf("task state = %q, want %q", created.State, task.StateReady)
	}
	if created.ProjectID != "proj-praxis" {
		t.Fatalf("task ProjectID = %q, want proj-praxis", created.ProjectID)
	}
	if len(created.Scope) != 3 || created.Scope[0] != "internal/webui/server.go" {
		t.Fatalf("unexpected parsed task Scope: %v", created.Scope)
	}
	if created.AgentRequest == nil || !strings.Contains(created.AgentRequest.Prompt, "Execution Plan:") {
		t.Fatalf("expected structured Execution Plan prompt, got %+v", created.AgentRequest)
	}
	if !strings.Contains(created.Objective, "Acceptance Checks: All internal/webui unit tests pass") {
		t.Fatalf("task Objective missing refined acceptance checks: %s", created.Objective)
	}
}

func TestNormalizeGitHubCloneURL(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		allowFile bool
		wantURL   string
		wantSlug  string
		wantErr   bool
	}{
		{
			name:     "shorthand owner/repo",
			raw:      "AcmeOrg/My-Service",
			wantURL:  "https://github.com/AcmeOrg/My-Service.git",
			wantSlug: "my-service",
		},
		{
			name:     "https github url",
			raw:      "https://github.com/emerson/praxis.git",
			wantURL:  "https://github.com/emerson/praxis.git",
			wantSlug: "praxis",
		},
		{
			name:     "ssh github url",
			raw:      "git@github.com:emerson/praxis",
			wantURL:  "git@github.com:emerson/praxis.git",
			wantSlug: "praxis",
		},
		{
			name:    "reject non-github host",
			raw:     "https://gitlab.com/emerson/praxis.git",
			wantErr: true,
		},
		{
			name:    "reject embedded credentials",
			raw:     "https://token@github.com/emerson/praxis.git",
			wantErr: true,
		},
		{
			name:    "reject option injection",
			raw:     "--upload-pack=evil",
			wantErr: true,
		},
		{
			name:      "reject file remote by default",
			raw:       "file:///tmp/origin.git",
			allowFile: false,
			wantErr:   true,
		},
		{
			name:      "allow file remote in test mode",
			raw:       "file:///tmp/demo-origin.git",
			allowFile: true,
			wantURL:   "file:///tmp/demo-origin.git",
			wantSlug:  "demo-origin",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotURL, gotSlug, err := normalizeGitHubCloneURL(tc.raw, tc.allowFile)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalizeGitHubCloneURL(%q) = (%q, %q), want error", tc.raw, gotURL, gotSlug)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeGitHubCloneURL(%q) unexpected error: %v", tc.raw, err)
			}
			if gotURL != tc.wantURL || gotSlug != tc.wantSlug {
				t.Fatalf("normalizeGitHubCloneURL(%q) = (%q, %q), want (%q, %q)", tc.raw, gotURL, gotSlug, tc.wantURL, tc.wantSlug)
			}
		})
	}
}

func runGitTestCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestProjectImportPushAndCleanupLifecycleWithBasePathAndCSRF(t *testing.T) {
	tmpDir := t.TempDir()
	projectsRoot := filepath.Join(tmpDir, "var-lib-praxis-projects")
	worktreesRoot := filepath.Join(tmpDir, "worktrees")
	dbPath := filepath.Join(tmpDir, "praxis.db")
	evidenceDir := filepath.Join(tmpDir, "evidence")
	ledgerPath := filepath.Join(tmpDir, "approvals.jsonl")

	// 1. Setup bare origin repository with an initial commit on main
	bareOrigin := filepath.Join(tmpDir, "widget-app.git")
	if err := os.MkdirAll(bareOrigin, 0o755); err != nil {
		t.Fatalf("MkdirAll bareOrigin: %v", err)
	}
	runGitTestCmd(t, bareOrigin, "init", "--bare", "-b", "main")

	seedRepo := filepath.Join(tmpDir, "seed")
	if err := os.MkdirAll(seedRepo, 0o755); err != nil {
		t.Fatalf("MkdirAll seedRepo: %v", err)
	}
	runGitTestCmd(t, seedRepo, "init", "-b", "main")
	runGitTestCmd(t, seedRepo, "config", "user.email", "seed@example.com")
	runGitTestCmd(t, seedRepo, "config", "user.name", "Seed")
	if err := os.WriteFile(filepath.Join(seedRepo, "README.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile seed README: %v", err)
	}
	runGitTestCmd(t, seedRepo, "add", "README.md")
	runGitTestCmd(t, seedRepo, "commit", "-m", "initial")
	runGitTestCmd(t, seedRepo, "remote", "add", "origin", bareOrigin)
	runGitTestCmd(t, seedRepo, "push", "origin", "main")
	initialCommit := runGitTestCmd(t, bareOrigin, "rev-parse", "refs/heads/main")

	srv, err := NewServer(ServerOptions{
		ListenAddr:         "127.0.0.1:8080",
		BasePath:           "/praxis",
		ProjectsRootDir:    projectsRoot,
		AllowFileGitRemote: true,
		DBPath:             dbPath,
		AppPaths: config.AppPaths{
			DBPath:             dbPath,
			WorktreesDir:       worktreesRoot,
			EvidenceDir:        evidenceDir,
			ApprovalLedgerPath: ledgerPath,
		},
		DefaultApprover:    "test-operator",
		ApprovalLedgerPath: ledgerPath,
		Now:                func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Verify defaultProjectsDir fallback when ProjectsRootDir is unset
	defaultSrv, err := NewServer(ServerOptions{
		ListenAddr: "127.0.0.1:8080",
		DBPath:     dbPath,
	})
	if err != nil {
		t.Fatalf("NewServer default: %v", err)
	}
	if got := defaultSrv.projectsRootDir(); got != "/var/lib/praxis/projects" {
		t.Fatalf("default projectsRootDir() = %q, want /var/lib/praxis/projects", got)
	}

	// 2. GET /praxis/projects/import issues CSRF cookie under /praxis/
	getImpReq := httptest.NewRequest(http.MethodGet, "/praxis/projects/import", nil)
	getImpRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getImpRec, getImpReq)
	if getImpRec.Code != http.StatusOK {
		t.Fatalf("GET /praxis/projects/import status = %d, want 200: %s", getImpRec.Code, getImpRec.Body.String())
	}
	if !strings.Contains(getImpRec.Body.String(), "/praxis/projects/import") {
		t.Fatalf("import page missing basePath action /praxis/projects/import")
	}

	var csrfCookie *http.Cookie
	for _, c := range getImpRec.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" || csrfCookie.Path != "/praxis/" {
		t.Fatalf("unexpected csrf cookie: %+v", csrfCookie)
	}

	// 3. CSRF enforcement on import, push, and cleanup endpoints
	for _, path := range []string{
		"/praxis/projects/import",
		"/praxis/projects/widget-app/push",
		"/praxis/projects/widget-app/cleanup",
		"/praxis/tasks/t-1/push",
	} {
		unauthReq := httptest.NewRequest(http.MethodPost, path, nil)
		unauthRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusForbidden {
			t.Fatalf("POST %s without CSRF status = %d, want 403", path, unauthRec.Code)
		}
	}

	// 4. POST /praxis/projects/import clones repository into projectsRoot/widget-app and registers project
	importForm := url.Values{
		"csrf_token":    {csrfCookie.Value},
		"repo_url":      {"file://" + bareOrigin},
		"name":          {"Widget App"},
		"target_branch": {"main"},
	}
	impReq := httptest.NewRequest(http.MethodPost, "/praxis/projects/import", strings.NewReader(importForm.Encode()))
	impReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	impReq.Header.Set("Sec-Fetch-Site", "same-origin")
	impReq.AddCookie(csrfCookie)
	impRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /praxis/projects/import status = %d, want 303: %s", impRec.Code, impRec.Body.String())
	}
	if loc := impRec.Header().Get("Location"); !strings.HasPrefix(loc, "/praxis/?notice=") {
		t.Fatalf("import redirect Location = %q, want prefix /praxis/?notice=", loc)
	}

	clonedDir := filepath.Join(projectsRoot, "widget-app")
	if _, err := os.Stat(filepath.Join(clonedDir, ".git")); err != nil {
		t.Fatalf("expected cloned .git directory at %s: %v", clonedDir, err)
	}

	// 5. Simulate a promoted commit locally in clonedDir and record task state
	runGitTestCmd(t, clonedDir, "config", "user.email", "praxis@example.com")
	runGitTestCmd(t, clonedDir, "config", "user.name", "Praxis Bot")
	if err := os.WriteFile(filepath.Join(clonedDir, "README.md"), []byte("v2 promoted\n"), 0o644); err != nil {
		t.Fatalf("WriteFile promoted README: %v", err)
	}
	runGitTestCmd(t, clonedDir, "add", "README.md")
	runGitTestCmd(t, clonedDir, "commit", "-m", "feat: promoted change")
	promotedCommit := runGitTestCmd(t, clonedDir, "rev-parse", "HEAD")
	if promotedCommit == initialCommit {
		t.Fatalf("expected new local commit different from initialCommit")
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	pendingTask := task.Task{
		ID:           "task-unpromoted",
		ProjectID:    "widget-app",
		Title:        "Awaiting review",
		Objective:    "Not promoted yet",
		Kind:         task.KindAgent,
		AgentRequest: &provider.ExecutionRequest{Prompt: "noop"},
		State:        task.StateAwaitingApproval,
		MaxAttempts:  2,
		Timeout:      time.Minute,
	}
	if err := store.Create(ctx, pendingTask); err != nil {
		_ = store.Close()
		t.Fatalf("Create pendingTask: %v", err)
	}
	_ = store.Close()

	// 6. Push must be rejected (409) for a task that has not been promoted yet
	pushForm := url.Values{"csrf_token": {csrfCookie.Value}}
	prematurePushReq := httptest.NewRequest(http.MethodPost, "/praxis/tasks/task-unpromoted/push", strings.NewReader(pushForm.Encode()))
	prematurePushReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	prematurePushReq.Header.Set("Sec-Fetch-Site", "same-origin")
	prematurePushReq.AddCookie(csrfCookie)
	prematurePushRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(prematurePushRec, prematurePushReq)
	if prematurePushRec.Code != http.StatusConflict {
		t.Fatalf("push before promotion status = %d, want 409", prematurePushRec.Code)
	}

	// 7. Cleanup must be blocked (409) while unpushed commits or awaiting_approval tasks exist
	prematureCleanReq := httptest.NewRequest(http.MethodPost, "/praxis/projects/widget-app/cleanup", strings.NewReader(pushForm.Encode()))
	prematureCleanReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	prematureCleanReq.Header.Set("Sec-Fetch-Site", "same-origin")
	prematureCleanReq.AddCookie(csrfCookie)
	prematureCleanRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(prematureCleanRec, prematureCleanReq)
	if prematureCleanRec.Code != http.StatusConflict {
		t.Fatalf("cleanup with awaiting_approval task status = %d, want 409", prematureCleanRec.Code)
	}

	// Mark task as promoted (StateSucceeded)
	store2, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open 2: %v", err)
	}
	tProm, err := store2.Get(ctx, "task-unpromoted")
	if err != nil {
		_ = store2.Close()
		t.Fatalf("Get task: %v", err)
	}
	if err := task.Transition(&tProm, task.StateSucceeded, "promoted", time.Now().UTC()); err != nil {
		_ = store2.Close()
		t.Fatalf("Transition: %v", err)
	}
	if err := store2.Update(ctx, tProm); err != nil {
		_ = store2.Close()
		t.Fatalf("Update: %v", err)
	}
	_ = store2.Close()

	// Cleanup still blocked before git push because local commit is ahead of origin/main
	unpushedCleanReq := httptest.NewRequest(http.MethodPost, "/praxis/projects/widget-app/cleanup", strings.NewReader(pushForm.Encode()))
	unpushedCleanReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	unpushedCleanReq.Header.Set("Sec-Fetch-Site", "same-origin")
	unpushedCleanReq.AddCookie(csrfCookie)
	unpushedCleanRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(unpushedCleanRec, unpushedCleanReq)
	if unpushedCleanRec.Code != http.StatusConflict {
		t.Fatalf("cleanup with unpushed commit status = %d, want 409: %s", unpushedCleanRec.Code, unpushedCleanRec.Body.String())
	}

	// 8. POST /praxis/tasks/task-unpromoted/push pushes promoted commit to origin
	validPushReq := httptest.NewRequest(http.MethodPost, "/praxis/tasks/task-unpromoted/push", strings.NewReader(pushForm.Encode()))
	validPushReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	validPushReq.Header.Set("Sec-Fetch-Site", "same-origin")
	validPushReq.AddCookie(csrfCookie)
	validPushRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(validPushRec, validPushReq)
	if validPushRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /praxis/tasks/task-unpromoted/push status = %d, want 303: %s", validPushRec.Code, validPushRec.Body.String())
	}

	remoteHeadAfterPush := runGitTestCmd(t, bareOrigin, "rev-parse", "refs/heads/main")
	if remoteHeadAfterPush != promotedCommit {
		t.Fatalf("origin main HEAD = %s, want promoted commit %s", remoteHeadAfterPush, promotedCommit)
	}

	// Create a project worktree directory to verify cleanup removes managed worktrees too
	projWorktreeDir := filepath.Join(worktreesRoot, "widget-app", "task-unpromoted-a1")
	if err := os.MkdirAll(projWorktreeDir, 0o755); err != nil {
		t.Fatalf("MkdirAll projWorktreeDir: %v", err)
	}

	// 9. POST /praxis/projects/widget-app/cleanup removes local VPS clone and deactivates project
	cleanReq := httptest.NewRequest(http.MethodPost, "/praxis/projects/widget-app/cleanup", strings.NewReader(pushForm.Encode()))
	cleanReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cleanReq.Header.Set("Sec-Fetch-Site", "same-origin")
	cleanReq.AddCookie(csrfCookie)
	cleanRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(cleanRec, cleanReq)
	if cleanRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /praxis/projects/widget-app/cleanup status = %d, want 303: %s", cleanRec.Code, cleanRec.Body.String())
	}

	if _, err := os.Stat(clonedDir); !os.IsNotExist(err) {
		t.Fatalf("expected clonedDir %s to be removed, stat err = %v", clonedDir, err)
	}
	if _, err := os.Stat(filepath.Join(worktreesRoot, "widget-app")); !os.IsNotExist(err) {
		t.Fatalf("expected project worktrees dir to be removed, stat err = %v", err)
	}

	store3, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open 3: %v", err)
	}
	cleanedProj, err := store3.GetProject(ctx, "widget-app")
	_ = store3.Close()
	if err != nil {
		t.Fatalf("GetProject widget-app: %v", err)
	}
	if cleanedProj.Active {
		t.Fatalf("expected cleaned project Active = false, got true")
	}

	// 10. Verify cleanup refuses to delete arbitrary directories outside projectsRoot
	outsideDir := filepath.Join(tmpDir, "outside-unmanaged-repo")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("MkdirAll outsideDir: %v", err)
	}
	store4, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open 4: %v", err)
	}
	extProj := project.Project{
		ID:           "unmanaged-proj",
		Name:         "Unmanaged",
		RootPath:     outsideDir,
		TargetBranch: "main",
		Active:       true,
	}
	if err := store4.CreateProject(ctx, extProj); err != nil {
		_ = store4.Close()
		t.Fatalf("CreateProject unmanaged: %v", err)
	}
	_ = store4.Close()

	outsideCleanReq := httptest.NewRequest(http.MethodPost, "/praxis/projects/unmanaged-proj/cleanup", strings.NewReader(pushForm.Encode()))
	outsideCleanReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	outsideCleanReq.Header.Set("Sec-Fetch-Site", "same-origin")
	outsideCleanReq.AddCookie(csrfCookie)
	outsideCleanRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(outsideCleanRec, outsideCleanReq)
	if outsideCleanRec.Code != http.StatusForbidden {
		t.Fatalf("cleanup outside projectsRoot status = %d, want 403", outsideCleanRec.Code)
	}
	if _, err := os.Stat(outsideDir); err != nil {
		t.Fatalf("outsideDir must remain untouched: %v", err)
	}
}
