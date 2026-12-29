package serve

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/gates"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func useTestGateMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newGateMetrics(mp.Meter(instrumentationName))
	prev := globalGateMetrics
	globalGateMetrics = func() gateMetrics { return m }
	t.Cleanup(func() {
		globalGateMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// collectGates flattens the gate instruments into "name{attrs}" -> value: a
// counter or gauge value, or a histogram's sum.
func collectGates(t *testing.T, reader *sdkmetric.ManualReader) map[string]float64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]float64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			key := func(set []string) string { return m.Name + "{" + strings.Join(set, ",") + "}" }
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					var attrs []string
					for _, a := range dp.Attributes.ToSlice() {
						attrs = append(attrs, string(a.Key)+"="+a.Value.Emit())
					}
					got[key(attrs)] = float64(dp.Value)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					var attrs []string
					for _, a := range dp.Attributes.ToSlice() {
						attrs = append(attrs, string(a.Key)+"="+a.Value.Emit())
					}
					got[key(attrs)] = dp.Sum
				}
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					got[m.Name] = float64(dp.Value)
				}
			case metricdata.Gauge[float64]:
				for _, dp := range data.DataPoints {
					got[m.Name] = dp.Value
				}
			}
		}
	}
	return got
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestGateTransitionsAreMeteredAndLogged(t *testing.T) {
	reader := useTestGateMetrics(t)
	f := newGateFixture(t)
	logs := &lockedBuffer{}
	f.s.Logger = slog.New(slog.NewTextHandler(logs, nil))

	var answered, expired api.Gate
	f.call("atlas", http.MethodPost, api.PathGates, api.GateRequest{Subject: "private subject"}, &answered)
	f.call("atlas", http.MethodPost, api.PathGates, api.GateRequest{Subject: "other subject", Timeout: "1m"}, &expired)
	f.clock.advance(90 * time.Second)
	if code, e := f.call("operator", http.MethodPost, api.GateAnswerPath(answered.ID), api.GateAnswerRequest{Answer: "approve", Note: "private note"}, nil); code != http.StatusOK {
		t.Fatalf("answer: %d %+v", code, e)
	}
	f.s.sweepGates("")

	got := collectGates(t, reader)
	for key, want := range map[string]float64{
		"crux.gates.outcomes{status=answered}":      1,
		"crux.gates.outcomes{status=expired}":       1,
		"crux.gates.wait.duration{status=answered}": 90,
		"crux.gates.wait.duration{status=expired}":  90,
		"crux.gates.waiting":                        0,
		"crux.gates.oldest_wait":                    0,
	} {
		if v, ok := got[key]; !ok || v != want {
			t.Errorf("%s = %v (present %v), want %v; all: %v", key, v, ok, want, got)
		}
	}
	out := logs.String()
	for _, want := range []string{
		`level=INFO msg="crux serve: gate opened" gate=` + expired.ID + ` timeout=1m0s`,
		`level=INFO msg="crux serve: gate answered" gate=` + answered.ID + ` status=answered`,
		`level=WARN msg="crux serve: gate expired with no answer" gate=` + expired.ID + ` status=expired`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "private") || strings.Contains(out, "other subject") {
		t.Errorf("log carries gate content:\n%s", out)
	}
}

func TestGateSweepLogsARepeatedFailureOnce(t *testing.T) {
	f := newGateFixture(t)
	logs := &lockedBuffer{}
	f.s.Logger = slog.New(slog.NewTextHandler(logs, nil))
	if err := os.WriteFile(filepath.Join(f.dir, gates.PendingDirName, "gate_bad.json"), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	last := f.s.sweepGates("")
	f.s.sweepGates(last)
	if n := strings.Count(logs.String(), "gate expiry sweep"); n != 1 {
		t.Fatalf("sweep failure logged %d times:\n%s", n, logs)
	}
}

func TestServeExpiresAnUnpolledGate(t *testing.T) {
	svc, err := gates.New(gates.Config{Dir: filepath.Join(t.TempDir(), gates.DirName)})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(newFakeRuntime())
	srv.Gates = svc
	srv.gateSweepInterval = 5 * time.Millisecond
	events := srv.subscribe()
	defer srv.unsubscribe(events)
	socket := filepath.Join(shortSocketDir(t), "crux.sock")
	ls, err := Listen(config.ServeConfig{Socket: socket})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ls) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if _, running := srv.gateSweepStatus(); running {
			t.Error("sweep still reported after Serve returned")
		}
	}()
	waitUntil(t, "sweep started", func() bool { _, running := srv.gateSweepStatus(); return running })

	// Opened after the first pass and never read again: only a tick can
	// expire it.
	g, _, err := svc.Open(gates.Caller{Name: "atlas", Principal: "project:atlas"}, gates.Request{Subject: "abandoned", Timeout: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "gate.expired", func() bool {
		for len(events) > 0 {
			if ev := <-events; ev.Type == api.EventGateExpired && strings.Contains(string(ev.Data), g.ID) {
				return true
			}
		}
		return false
	})

	// Staleness is not asserted: at a 5ms interval it depends on scheduling.
	loops := srv.backgroundLoops(time.Now())
	if len(loops) != 1 || loops[0].Name != gateSweepLoop || loops[0].IntervalSeconds != 0.005 {
		t.Fatalf("background loops = %+v", loops)
	}
}
