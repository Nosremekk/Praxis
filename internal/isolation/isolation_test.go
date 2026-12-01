package isolation

import (
	"context"
	"errors"
	"testing"
)

func TestRequireFailsClosedWhenIsolationUnavailable(t *testing.T) {
	t.Parallel()

	unavailable := ProbeReport{
		SetpgidAvailable: true,
		BwrapFunctional:  false,
		BwrapDetail:      "user namespaces disabled in container/sandbox",
	}

	if err := Require(unavailable, LevelProcessGroup); err != nil {
		t.Fatalf("expected LevelProcessGroup allowed, got %v", err)
	}
	if err := Require(unavailable, LevelSandbox); !errors.Is(err, ErrIsolationUnavailable) {
		t.Fatalf("expected ErrIsolationUnavailable when sandbox is unavailable, got %v", err)
	}

	available := ProbeReport{
		SetpgidAvailable: true,
		BwrapPath:        "/usr/bin/bwrap",
		BwrapFunctional:  true,
		BwrapDetail:      "verified functional",
	}
	if err := Require(available, LevelSandbox); err != nil {
		t.Fatalf("expected LevelSandbox allowed when verified, got %v", err)
	}
}

func TestProbeRunsDeterministically(t *testing.T) {
	t.Parallel()

	rep := Probe(context.Background())
	if !rep.SetpgidAvailable {
		t.Fatal("expected SetpgidAvailable=true on Linux")
	}
	if rep.BwrapDetail == "" || rep.UnshareDetail == "" || rep.SystemdDetail == "" {
		t.Fatalf("expected diagnostic details populated in ProbeReport: %+v", rep)
	}
}

func TestConfinementSuiteReportsTruthfully(t *testing.T) {
	t.Parallel()

	rep, err := RunConfinementSuite(context.Background())
	if err != nil {
		t.Fatalf("RunConfinementSuite error: %v", err)
	}
	if len(rep.Checks) != 11 {
		t.Fatalf("expected 11 confinement checks, got %d", len(rep.Checks))
	}
	if !rep.AllExecutedOK {
		t.Fatalf("expected all executed confinement checks to pass, got %+v", rep.Checks)
	}
}
