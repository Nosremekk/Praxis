package webui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/provider"
	"praxis/internal/storage"
)

func TestDashboardQuotaAndDiskCards_WithBasePathAndCSRF(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "praxis.db")
	now := time.Date(2026, 12, 8, 13, 45, 0, 0, time.UTC)

	store, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "test-quota-disk-init"})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}

	const gib = uint64(1024 * 1024 * 1024)
	simQuota := &provider.SimulatedMetadataProvider{
		ID:      "antigravity-cli",
		Version: "1.5.22",
		Now:     func() time.Time { return now },
		RawQuotaOutput: `{
			"status": "SUCCESS",
			"command": {
				"name": "usage",
				"data": {
					"groups": [
						{
							"name": "Gemini Models",
							"description": "Models within this group: Gemini 4 Carbon, Gemini 4 Neon",
							"buckets": [
								{
									"id": "gemini-5h",
									"window": "5h",
									"remaining_fraction": 0.725,
									"reset_time": "2026-12-08T18:00:00Z"
								},
								{
									"id": "gemini-weekly",
									"window": "weekly",
									"remaining_fraction": 0.41,
									"reset_time": "2026-12-14T00:00:00Z"
								}
							]
						},
						{
							"name": "Claude and GPT models",
							"description": "Models within this group: Claude Opus 5.5",
							"buckets": [
								{
									"id": "3p-weekly",
									"window": "weekly",
									"remaining_fraction": 0.15,
									"reset_time": "2026-12-13T00:00:00Z"
								}
							]
						}
					]
				}
			}
		}`,
	}

	srv, err := NewServer(ServerOptions{
		ListenAddr:      "127.0.0.1:8090",
		BasePath:        "/praxis",
		ProjectsRootDir: tmpDir,
		DBPath:          dbPath,
		Now:             func() time.Time { return now },
		QuotaObserver:   simQuota,
		DiskProbePath:   "/var/lib/praxis",
		DiskStatFunc: func(path string) (DiskStats, error) {
			if path != "/var/lib/praxis" {
				t.Fatalf("unexpected probe path: %q", path)
			}
			return DiskStats{
				TotalBytes: 80 * gib,
				UsedBytes:  28 * gib,
				FreeBytes:  52 * gib,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := srv.Handler()

	// 1. Before any quota observation: renders honest unknown/unavailable states and disk free/used metrics.
	reqGet := httptest.NewRequest(http.MethodGet, "/praxis/", nil)
	recGet := httptest.NewRecorder()
	handler.ServeHTTP(recGet, reqGet)

	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /praxis/ status = %d, want 200 (body: %s)", recGet.Code, recGet.Body.String())
	}
	initialHTML := recGet.Body.String()

	for _, mustContain := range []string{
		`id="antigravity-quota-card"`,
		`Antigravity CLI Quota`,
		`antigravity-cli`,
		`5h Window`,
		`Weekly Window`,
		`nenhuma observação registrada`,
		`indisponível`,
		`action="/praxis/quota/refresh"`,
		`id="vps-disk-card"`,
		`VPS Disk Space`,
		`/var/lib/praxis`,
		`80.00 GiB`,
		`52.00 GiB`,
		`28.00 GiB`,
		`65.0% available`,
		`35.0% used`,
	} {
		if !strings.Contains(initialHTML, mustContain) {
			t.Errorf("initial dashboard HTML missing %q", mustContain)
		}
	}

	// Ensure clean UI without chatbot widgets/elements.
	lowerHTML := strings.ToLower(initialHTML)
	for _, forbidden := range []string{"chatbot", "chat-widget", "assistant-chat"} {
		if strings.Contains(lowerHTML, forbidden) {
			t.Errorf("dashboard HTML must not contain %q", forbidden)
		}
	}

	var csrfCookie *http.Cookie
	for _, c := range recGet.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil || csrfCookie.Value == "" {
		t.Fatalf("expected %s cookie on dashboard response", csrfCookieName)
	}
	if csrfCookie.Path != "/praxis/" {
		t.Errorf("csrf cookie Path = %q, want /praxis/", csrfCookie.Path)
	}

	// 2. POST /praxis/quota/refresh without CSRF token must be rejected with 403 Forbidden.
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/praxis/quota/refresh", nil)
	reqNoCSRF.AddCookie(csrfCookie)
	recNoCSRF := httptest.NewRecorder()
	handler.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF status = %d, want 403", recNoCSRF.Code)
	}

	// 3. POST /praxis/quota/refresh with cross-site Sec-Fetch-Site must be rejected with 403 Forbidden.
	form := url.Values{"csrf_token": {csrfCookie.Value}}
	reqCrossSite := httptest.NewRequest(http.MethodPost, "/praxis/quota/refresh", strings.NewReader(form.Encode()))
	reqCrossSite.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCrossSite.AddCookie(csrfCookie)
	recCrossSite := httptest.NewRecorder()
	handler.ServeHTTP(recCrossSite, reqCrossSite)
	if recCrossSite.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST status = %d, want 403", recCrossSite.Code)
	}

	// 4. Valid POST /praxis/quota/refresh persists quota snapshot and redirects under basePath.
	reqRefresh := httptest.NewRequest(http.MethodPost, "/praxis/quota/refresh", strings.NewReader(form.Encode()))
	reqRefresh.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqRefresh.AddCookie(csrfCookie)
	recRefresh := httptest.NewRecorder()
	handler.ServeHTTP(recRefresh, reqRefresh)

	if recRefresh.Code != http.StatusSeeOther {
		t.Fatalf("POST /praxis/quota/refresh status = %d, want 303 (body: %s)", recRefresh.Code, recRefresh.Body.String())
	}
	loc := recRefresh.Header().Get("Location")
	if !strings.HasPrefix(loc, "/praxis/?notice=") {
		t.Fatalf("redirect Location = %q, want prefix /praxis/?notice=", loc)
	}

	// 5. Follow redirect: dashboard displays 5h and weekly remaining quotas and group breakdown.
	reqAfter := httptest.NewRequest(http.MethodGet, loc, nil)
	reqAfter.AddCookie(csrfCookie)
	recAfter := httptest.NewRecorder()
	handler.ServeHTTP(recAfter, reqAfter)

	if recAfter.Code != http.StatusOK {
		t.Fatalf("GET after refresh status = %d, want 200", recAfter.Code)
	}
	afterHTML := recAfter.Body.String()
	for _, mustContain := range []string{
		`72.5%`,
		`15.0%`,
		`41.0%`,
		`Gemini Models`,
		`Claude and GPT models`,
		`2026-12-08 18:00 UTC`,
		`2026-12-13 00:00 UTC`,
		`Quota refreshed`,
	} {
		if !strings.Contains(afterHTML, mustContain) {
			t.Errorf("refreshed dashboard HTML missing %q", mustContain)
		}
	}
}

func TestDashboardDiskErrorAndRealLocalStatfs(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "praxis.db")

	store, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "test-disk-real"})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	_ = store.Close()

	// Verify real syscall.Statfs helper works on local workspace temp dir.
	realStats, err := readLocalDiskStats(tmpDir)
	if err != nil {
		t.Fatalf("readLocalDiskStats(%q): %v", tmpDir, err)
	}
	if realStats.TotalBytes == 0 {
		t.Fatalf("expected TotalBytes > 0, got %+v", realStats)
	}

	// Verify graceful fallback when DiskStatFunc fails.
	srv, err := NewServer(ServerOptions{
		ListenAddr:      "127.0.0.1:8091",
		ProjectsRootDir: tmpDir,
		DBPath:          dbPath,
		DiskProbePath:   "/mnt/unavailable",
		DiskStatFunc: func(string) (DiskStats, error) {
			return DiskStats{}, errors.New("statfs permission denied")
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Disk metrics unavailable") || !strings.Contains(body, "statfs permission denied") {
		t.Errorf("expected graceful unavailable message in body, got: %s", body)
	}
}
