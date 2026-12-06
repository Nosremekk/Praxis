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
