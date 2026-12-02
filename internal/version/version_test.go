package version

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestCurrentAndString(t *testing.T) {
	t.Parallel()

	info := Current()

	if info.Name != "praxis" {
		t.Fatalf("expected Name %q, got %q", "praxis", info.Name)
	}
	if info.Version == "" {
		t.Fatal("expected non-empty Version")
	}
	if info.GoVersion != runtime.Version() {
		t.Fatalf("expected GoVersion %q, got %q", runtime.Version(), info.GoVersion)
	}
	if info.OS != runtime.GOOS {
		t.Fatalf("expected OS %q, got %q", runtime.GOOS, info.OS)
	}
	if info.Arch != runtime.GOARCH {
		t.Fatalf("expected Arch %q, got %q", runtime.GOARCH, info.Arch)
	}

	rendered := info.String()
	for _, token := range []string{"praxis", info.Version, info.Commit, info.BuildTime, info.GoVersion, info.OS + "/" + info.Arch} {
		if !strings.Contains(rendered, token) {
			t.Errorf("expected String() %q to contain %q", rendered, token)
		}
	}
}

func TestInfoJSONSerialization(t *testing.T) {
	t.Parallel()

	original := Info{
		Name:      "praxis",
		Version:   "0.1.0-test",
		Commit:    "abc1234",
		BuildTime: "2026-12-01T00:00:00Z",
		GoVersion: "go1.26.11",
		OS:        "linux",
		Arch:      "amd64",
	}

	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("unexpected marshal error: %v", err)
	}

	var decoded Info
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unexpected unmarshal error: %v", err)
	}

	if decoded != original {
		t.Fatalf("roundtrip mismatch: got %+v, want %+v", decoded, original)
	}
}

func TestInfoShort(t *testing.T) {
	t.Parallel()

	info := Info{
		Version: "0.1.0-test",
		Commit:  "abc1234",
	}

	got := info.Short()
	want := "0.1.0-test@abc1234"
	if got != want {
		t.Fatalf("expected Short() %q, got %q", want, got)
	}
}
