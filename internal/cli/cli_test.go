package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"praxis/internal/version"
)

func emptyEnv(string) string { return "" }

func TestRunHelpVariants(t *testing.T) {
	t.Parallel()

	cases := [][]string{
		{},
		{"help"},
		{"-h"},
		{"--help"},
		{"help", "help"},
		{"help", "-h"},
		{"help", "--help"},
		{"help", "version"},
		{"help", "demo"},
		{"version", "-h"},
		{"demo", "-h"},
	}

	for _, args := range cases {
		args := args
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := Run(args, &stdout, &stderr, emptyEnv)
			if code != ExitOK {
				t.Fatalf("args %v: expected exit %d, got %d (stderr: %s)", args, ExitOK, code, stderr.String())
			}
			if !strings.Contains(stdout.String(), "Uso:") {
				t.Fatalf("args %v: expected usage text in stdout, got %q", args, stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("args %v: expected empty stderr at default info level, got %q", args, stderr.String())
			}
		})
	}
}

func TestRunVersionTextAndJSON(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"version"}, {"-v"}, {"--version"}} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr, emptyEnv)
		if code != ExitOK {
			t.Fatalf("args %v: expected exit %d, got %d (stderr: %s)", args, ExitOK, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "praxis ") {
			t.Fatalf("args %v: unexpected version output %q", args, stdout.String())
		}
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"-log-level", "debug", "-log-format", "json", "version", "--json"}, &stdout, &stderr, emptyEnv)
	if code != ExitOK {
		t.Fatalf("expected exit %d, got %d (stderr: %s)", ExitOK, code, stderr.String())
	}

	var gotInfo version.Info
	if err := json.Unmarshal(stdout.Bytes(), &gotInfo); err != nil {
		t.Fatalf("stdout is not clean JSON (%v): %q", err, stdout.String())
	}
	if gotInfo.Name != "praxis" {
		t.Fatalf("expected Name=praxis, got %q", gotInfo.Name)
	}

	// Em nível debug e formato json, o log estruturado deve ir apenas para stderr.
	if !strings.Contains(stderr.String(), `"msg":"executing version command"`) {
		t.Fatalf("expected structured debug log in stderr, got %q", stderr.String())
	}
}

func TestRunWithConfigFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgFile, []byte(`{"log_level":"debug","log_format":"text"}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"-config", cfgFile, "help"}, &stdout, &stderr, emptyEnv)
	if code != ExitOK {
		t.Fatalf("expected exit %d, got %d (stderr: %s)", ExitOK, code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "displaying general help") {
		t.Fatalf("expected debug log from config file on stderr, got %q", stderr.String())
	}
}

func TestRunDemoTextAndJSON(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := Run([]string{"demo"}, &stdout, &stderr, emptyEnv)
	if code != ExitOK {
		t.Fatalf("demo text failed: exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "demo-det-1") || !strings.Contains(stdout.String(), "demo-det-2") {
		t.Fatalf("expected deterministic tasks in demo output, got: %s", stdout.String())
	}

	var jsonOut, jsonErr bytes.Buffer
	code = Run([]string{"demo", "--json"}, &jsonOut, &jsonErr, emptyEnv)
	if code != ExitOK {
		t.Fatalf("demo json failed: exit=%d stderr=%s", code, jsonErr.String())
	}

	var report demoReport
	if err := json.Unmarshal(jsonOut.Bytes(), &report); err != nil {
		t.Fatalf("invalid demo json (%v): %s", err, jsonOut.String())
	}
	if report.Metrics.DeterministicTasks != 2 || report.Metrics.AgentTasks != 2 || report.Metrics.Blocked != 1 || report.Metrics.Succeeded != 3 {
		t.Fatalf("unexpected demo metrics: %+v", report.Metrics)
	}
	if report.Metrics.ObservedTokens != nil {
		t.Fatalf("expected nil ObservedTokens in offline demo")
	}
}

func TestRunPersistentCLIFlowAndDemo(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "cli.db")
	projDir := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatalf("mkdir proj: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "doc.txt"), []byte("hello cli\n"), 0o600); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	runStep := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		code := Run(args, &out, &errBuf, emptyEnv)
		return out.String(), errBuf.String(), code
	}

	if _, e, c := runStep("-db", dbPath, "project", "add", "-id", "p1", "-name", "TestProj", "-path", projDir, "-max-auth", "1", "-tools", "hash.sha256"); c != ExitOK {
		t.Fatalf("project add failed: code=%d err=%s", c, e)
	}
	if out, e, c := runStep("-db", dbPath, "project", "list"); c != ExitOK || !strings.Contains(out, "TestProj") {
		t.Fatalf("project list failed: code=%d out=%s err=%s", c, out, e)
	}
	if _, e, c := runStep("-db", dbPath, "task", "create", "-id", "t1", "-project", "p1", "-title", "Hash doc", "-tool", "hash.sha256", "-input", `{"path":"doc.txt"}`); c != ExitOK {
		t.Fatalf("task create failed: code=%d err=%s", c, e)
	}
	if out, e, c := runStep("-db", dbPath, "task", "run", "-id", "t1"); c != ExitOK || !strings.Contains(out, "succeeded") {
		t.Fatalf("task run failed: code=%d out=%s err=%s", c, out, e)
	}
	if out, e, c := runStep("-db", dbPath, "task", "show", "-id", "t1"); c != ExitOK || !strings.Contains(out, `"state": "succeeded"`) {
		t.Fatalf("task show failed: code=%d out=%s err=%s", c, out, e)
	}
	if out, e, c := runStep("-db", dbPath, "recover"); c != ExitOK || !strings.Contains(out, "0 tarefa(s)") {
		t.Fatalf("recover failed: code=%d out=%s err=%s", c, out, e)
	}
	if out, e, c := runStep("demo-persistent"); c != ExitOK || !strings.Contains(out, "task-hash-ok") || !strings.Contains(out, "awaiting_approval") {
		t.Fatalf("demo-persistent failed: code=%d out=%s err=%s", c, out, e)
	}
	if out, e, c := runStep("demo-validate"); c != ExitOK || !strings.Contains(out, "verdict=rejected") || !strings.Contains(out, "rejected_tampered=true") {
		t.Fatalf("demo-validate failed: code=%d out=%s err=%s", c, out, e)
	}
	if out, e, c := runStep("confinement-test"); c != ExitOK || !strings.Contains(out, "descendant_process_termination") {
		t.Fatalf("confinement-test failed: code=%d out=%s err=%s", c, out, e)
	}
}

func TestRunErrorCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		args    []string
		env     map[string]string
		wantSub string
	}{
		{
			name:    "unknown command",
			args:    []string{"orchestrate"},
			wantSub: "comando desconhecido",
		},
		{
			name:    "unknown global flag",
			args:    []string{"--unknown-flag"},
			wantSub: "flag provided but not defined",
		},
		{
			name:    "unknown help topic",
			args:    []string{"help", "deploy"},
			wantSub: "tópico desconhecido",
		},
		{
			name:    "too many help args",
			args:    []string{"help", "version", "extra"},
			wantSub: "no máximo um comando",
		},
		{
			name:    "extra args to version",
			args:    []string{"version", "unexpected"},
			wantSub: "argumentos inesperados",
		},
		{
			name:    "extra args to -version flag",
			args:    []string{"-version", "extra"},
			wantSub: "argumentos inesperados",
		},
		{
			name:    "invalid log level flag",
			args:    []string{"-log-level", "loud", "version"},
			wantSub: "invalid log level",
		},
		{
			name:    "invalid log format env",
			args:    []string{"version"},
			env:     map[string]string{"PRAXIS_LOG_FORMAT": "binary"},
			wantSub: "invalid log format",
		},
		{
			name:    "missing config file",
			args:    []string{"-config", "/nonexistent/praxis-config.json", "version"},
			wantSub: "open config file",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			getenv := func(k string) string {
				if tc.env == nil {
					return ""
				}
				return tc.env[k]
			}

			code := Run(tc.args, &stdout, &stderr, getenv)
			if code != ExitUsage {
				t.Fatalf("expected exit code %d, got %d (stderr: %s)", ExitUsage, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantSub) {
				t.Fatalf("expected stderr to contain %q, got %q", tc.wantSub, stderr.String())
			}
		})
	}
}
