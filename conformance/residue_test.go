package conformance_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/conformance"
)

// Closes crux#595's conformance residue: the R12 and R13 probes' error arms,
// which only run against a backend whose read paths misbehave — a runtime
// whose archive listing fails, answers for an agent that is not defined or
// lists a log with no ID, and one whose definition reads back wrong (no
// process, wrong mode, wrong effective backend, wrong invocation metadata).
// The wrappers override one method each on the baseline target's runtime.

// overrider is a crux.Runtime with single-method overrides for the probes'
// read paths; nil fields fall through to the wrapped runtime.
type overrider struct {
	crux.Runtime
	listKickLogs       func(string) ([]crux.KickLogInfo, error)
	getStatusFast      func(string) (*crux.Process, error)
	effectiveBackend   func(string) (string, bool)
	invocationMetadata func(string) (string, string, string, bool)
}

func (o overrider) ListKickLogs(name string) ([]crux.KickLogInfo, error) {
	if o.listKickLogs != nil {
		return o.listKickLogs(name)
	}
	return o.Runtime.ListKickLogs(name)
}

func (o overrider) GetStatusFast(name string) (*crux.Process, error) {
	if o.getStatusFast != nil {
		return o.getStatusFast(name)
	}
	return o.Runtime.GetStatusFast(name)
}

func (o overrider) EffectiveBackend(name string) (string, bool) {
	if o.effectiveBackend != nil {
		return o.effectiveBackend(name)
	}
	return o.Runtime.EffectiveBackend(name)
}

func (o overrider) InvocationMetadata(name string) (string, string, string, bool) {
	if o.invocationMetadata != nil {
		return o.invocationMetadata(name)
	}
	return o.Runtime.InvocationMetadata(name)
}

// probeGap runs the suite with the target's runtime wrapped and returns the
// named requirement's evidence, which must be a failed probe.
func probeGap(t *testing.T, wrap func(crux.Runtime) crux.Runtime, id string) string {
	t.Helper()
	target := cruxTarget(t)
	target.Declarations = nil
	target.Runtime = wrap(target.Runtime)
	rep := conformance.Run(context.Background(), target)
	for _, res := range rep.Results {
		if res.Requirement.ID == id {
			if res.Status != conformance.StatusGap || !strings.HasPrefix(res.Evidence, "probe failed") {
				t.Fatalf("%s = %s (%s), want a failed probe", id, res.Status, res.Evidence)
			}
			return res.Evidence
		}
	}
	t.Fatalf("%s missing from the report", id)
	return ""
}

func TestKickLogArchiveProbeFailureArms(t *testing.T) {
	t.Run("listing fails", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, listKickLogs: func(string) ([]crux.KickLogInfo, error) {
				return nil, errors.New("archive unavailable")
			}}
		}, "R12")
		if !strings.Contains(ev, "ListKickLogs") || !strings.Contains(ev, "archive unavailable") {
			t.Fatalf("evidence does not name the failed listing: %s", ev)
		}
	})
	t.Run("archive answers for an undefined agent", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, listKickLogs: func(string) ([]crux.KickLogInfo, error) {
				return nil, nil
			}}
		}, "R12")
		if !strings.Contains(ev, "answered for an agent that is not defined") {
			t.Fatalf("evidence does not name the refusal gap: %s", ev)
		}
	})
	t.Run("archived log with no ID", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, listKickLogs: func(name string) ([]crux.KickLogInfo, error) {
				if name == "conf-writer" {
					return []crux.KickLogInfo{{ID: "   "}}, nil
				}
				return nil, errors.New("no archive")
			}}
		}, "R12")
		if !strings.Contains(ev, "no ID") {
			t.Fatalf("evidence does not name the unreadable log: %s", ev)
		}
	})
}

func TestDeclarativeDefinitionProbeFailureArms(t *testing.T) {
	t.Run("status read fails", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, getStatusFast: func(string) (*crux.Process, error) {
				return nil, errors.New("status pipe broken")
			}}
		}, "R13")
		if !strings.Contains(ev, "GetStatusFast") {
			t.Fatalf("evidence does not name the failed read: %s", ev)
		}
	})
	t.Run("no process", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, getStatusFast: func(string) (*crux.Process, error) {
				return nil, nil
			}}
		}, "R13")
		if !strings.Contains(ev, "returned no process") {
			t.Fatalf("evidence does not name the missing process: %s", ev)
		}
	})
	t.Run("mode reads back wrong", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, getStatusFast: func(name string) (*crux.Process, error) {
				p, err := rt.GetStatusFast(name)
				if p != nil {
					cfg := p.Config
					cfg.Mode = "ADVISORY"
					p = &crux.Process{Name: p.Name, ID: p.ID, Config: cfg, State: p.State}
				}
				return p, err
			}}
		}, "R13")
		if !strings.Contains(ev, "reads back with mode") {
			t.Fatalf("evidence does not name the mode mismatch: %s", ev)
		}
	})
	t.Run("effective backend disagrees", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, effectiveBackend: func(string) (string, bool) {
				return "codex", true
			}}
		}, "R13")
		if !strings.Contains(ev, "EffectiveBackend") {
			t.Fatalf("evidence does not name the backend mismatch: %s", ev)
		}
	})
	t.Run("invocation metadata disagrees", func(t *testing.T) {
		ev := probeGap(t, func(rt crux.Runtime) crux.Runtime {
			return overrider{Runtime: rt, invocationMetadata: func(string) (string, string, string, bool) {
				return "codex", "opus", "high", true
			}}
		}, "R13")
		if !strings.Contains(ev, "InvocationMetadata") {
			t.Fatalf("evidence does not name the metadata mismatch: %s", ev)
		}
	})
}
