package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestMainRunDelegation(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := run([]string{"version"}, &stdout, &stderr, func(string) string { return "" })
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "praxis ") {
		t.Fatalf("expected version string in stdout, got %q", stdout.String())
	}
}
