package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestParseLevel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		input   string
		want    slog.Level
		wantErr bool
	}{
		{input: "debug", want: slog.LevelDebug},
		{input: "DEBUG", want: slog.LevelDebug},
		{input: " info ", want: slog.LevelInfo},
		{input: "warn", want: slog.LevelWarn},
		{input: "error", want: slog.LevelError},
		{input: "", wantErr: true},
		{input: "trace", wantErr: true},
		{input: "warning", wantErr: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			got, err := ParseLevel(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for input %q, got nil", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for input %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("got level %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNormalizeFormat(t *testing.T) {
	t.Parallel()

	cases := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{input: "text", want: FormatText},
		{input: " TEXT ", want: FormatText},
		{input: "json", want: FormatJSON},
		{input: "JSON", want: FormatJSON},
		{input: "", wantErr: true},
		{input: "yaml", wantErr: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			got, err := NormalizeFormat(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for format %q, got nil", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for format %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("got format %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewLoggerTextAndFiltering(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger, err := New(&buf, "warn", "text")
	if err != nil {
		t.Fatalf("unexpected error creating logger: %v", err)
	}

	logger.Info("ignored message", "step", 1)
	logger.Warn("visible warning", "component", "foundation")

	out := buf.String()
	if strings.Contains(out, "ignored message") {
		t.Fatalf("expected info message to be filtered out at warn level, got: %s", out)
	}
	if !strings.Contains(out, "visible warning") || !strings.Contains(out, "component=foundation") {
		t.Fatalf("expected warning message and structured attribute in output, got: %s", out)
	}
}

func TestNewLoggerJSONAndNilWriter(t *testing.T) {
	t.Parallel()

	if _, err := New(nil, "info", "text"); err != nil {
		t.Fatalf("expected nil writer to fall back safely, got error: %v", err)
	}

	var buf bytes.Buffer
	logger, err := New(&buf, "debug", "json")
	if err != nil {
		t.Fatalf("unexpected error creating json logger: %v", err)
	}

	logger.Debug("structured event", "phase", "1.0")

	var payload map[string]any
	if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
		t.Fatalf("expected valid JSON log line, got error %v for %q", err, buf.String())
	}

	if payload["msg"] != "structured event" {
		t.Fatalf("expected msg %q, got %v", "structured event", payload["msg"])
	}
	if payload["phase"] != "1.0" {
		t.Fatalf("expected phase %q, got %v", "1.0", payload["phase"])
	}
}

func TestNewLoggerValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := New(nil, "invalid", "text"); err == nil {
		t.Fatal("expected error for invalid log level")
	}
	if _, err := New(nil, "info", "xml"); err == nil {
		t.Fatal("expected error for invalid log format")
	}
}
