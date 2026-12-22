package lanes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux/api"
	"github.com/nats-io/nats.go"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestOperationOutcome(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, outcomeOK},
		{ErrEmpty, outcomeEmpty},
		{ErrInvalid, outcomeInvalid},
		{ErrForbidden, outcomeForbidden},
		{fmt.Errorf("%w: registry differs", ErrConflict), outcomeConflict},
		{ErrCursor, outcomeCursor},
		{ErrStale, outcomeStale},
		{ErrCapacity, outcomeCapacity},
		{backend(errors.New("nats: timeout")), outcomeUnavailable},
		{context.Canceled, outcomeCancelled},
		{context.DeadlineExceeded, outcomeTimeout},
		{errors.New("boom"), outcomeError},
	} {
		if got := operationOutcome(tc.err); got != tc.want {
			t.Errorf("operationOutcome(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// collectOperations returns operation-counter totals keyed "op/lane/outcome"
// and checks every histogram point carries the same bounded attribute set.
func collectOperations(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	histograms := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				if m.Name != opOutcomeMetric {
					t.Fatalf("unexpected counter %q", m.Name)
				}
				for _, dp := range data.DataPoints {
					if dp.Attributes.Len() != 3 {
						t.Fatalf("counter attributes = %v, want operation, lane and outcome only", dp.Attributes.ToSlice())
					}
					op, _ := dp.Attributes.Value(attrOperation)
					lane, _ := dp.Attributes.Value(attrLane)
					outcome, _ := dp.Attributes.Value(attrOutcome)
					out[op.AsString()+"/"+lane.AsString()+"/"+outcome.AsString()] += dp.Value
				}
			case metricdata.Histogram[float64]:
				if m.Name != opDurationMetric {
					t.Fatalf("unexpected histogram %q", m.Name)
				}
				for _, dp := range data.DataPoints {
					histograms += int(dp.Count)
				}
			}
		}
	}
	var total int64
	for _, n := range out {
		total += n
	}
	if int64(histograms) != total {
		t.Fatalf("duration samples = %d, operation count = %d", histograms, total)
	}
	return out
}

func TestBrokerOperationMetrics(t *testing.T) {
	b := testBroker(t, nil)
	reader := sdkmetric.NewManualReader()
	b.metrics = newLaneMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	ctx := context.Background()

	publish(t, b, "work-1", api.LaneWork)
	if _, err := b.Publish(ctx, "atlas", "shared", api.LanePublish{ID: "bad id", Kind: api.LaneWork, Schema: "s", Payload: []byte("{}")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid publish error = %v", err)
	}
	// An unconfigured lane is caller input: it must not become a label.
	if _, err := b.Publish(ctx, "atlas", "attacker-chosen", api.LanePublish{ID: "x", Kind: api.LaneWork, Schema: "s", Payload: []byte("{}")}); err == nil {
		t.Fatal("publish to an unknown lane succeeded")
	}
	if _, err := b.Replay(ctx, "atlas", "shared", 0, 10); err != nil {
		t.Fatal(err)
	}
	c := claim(t, b, "atlas", "workers")
	if _, err := b.Claim(ctx, "atlas", "shared", "workers"); !errors.Is(err, ErrEmpty) {
		t.Fatalf("second claim error = %v, want ErrEmpty", err)
	}
	if _, err := b.Renew(ctx, "atlas", "shared", "workers", receipt(c)); err != nil {
		t.Fatal(err)
	}
	if err := b.Ack(ctx, "atlas", "shared", "workers", receipt(c)); err != nil {
		t.Fatal(err)
	}
	if err := b.Nack(ctx, "atlas", "shared", "workers", receipt(c)); !errors.Is(err, ErrStale) {
		t.Fatalf("nack after ack error = %v, want ErrStale", err)
	}
	if _, err := b.RecoverGroup(ctx, "atlas", "shared", "workers", api.LaneRecover{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("recover error = %v, want ErrInvalid", err)
	}

	got := collectOperations(t, reader)
	want := map[string]int64{
		"publish/shared/ok":      1,
		"publish/shared/invalid": 1,
		"replay/shared/ok":       1,
		"claim/shared/ok":        1,
		"claim/shared/empty":     1,
		"renew/shared/ok":        1,
		"ack/shared/ok":          1,
		"nack/shared/stale":      1,
		"recover/shared/invalid": 1,
	}
	for key, n := range want {
		if got[key] != n {
			t.Errorf("%s = %d, want %d (all: %v)", key, got[key], n, got)
		}
	}
	var unknown int64
	for key, n := range got {
		if strings.Contains(key, "attacker-chosen") {
			t.Fatalf("caller-supplied lane became a label: %v", got)
		}
		if strings.HasPrefix(key, "publish/"+laneUnknown+"/") {
			unknown += n
		}
	}
	if unknown != 1 {
		t.Fatalf("unknown-lane publishes = %d, want 1 (all: %v)", unknown, got)
	}
}

func TestBrokerWithoutOpenRecordsOnGlobalMeter(t *testing.T) {
	b := &Broker{registry: map[string]api.Lane{}}
	var err error = ErrInvalid
	b.observe(opPublish, "shared", time.Now(), &err) // must not panic on zero-value instruments
}

func TestConnectionHandlersLogStatusWithoutURL(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	var opts nats.Options
	for _, option := range connectionHandlers(logger) {
		if err := option(&opts); err != nil {
			t.Fatal(err)
		}
	}
	if opts.DisconnectedErrCB == nil || opts.ReconnectedCB == nil {
		t.Fatal("disconnect and reconnect handlers are not registered")
	}

	opts.DisconnectedErrCB(nil, nil)
	if buf.Len() != 0 {
		t.Fatalf("a clean close logged %q", buf.String())
	}
	opts.DisconnectedErrCB(nil, errors.New("read tcp: connection reset by peer"))
	opts.ReconnectedCB(nil)
	out := buf.String()
	for _, want := range []string{"level=WARN", "status=disconnected", "connection reset by peer", "level=INFO", "status=reconnected"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, "nats://") {
		t.Errorf("log leaks the server URL: %q", out)
	}
}

func TestOpenLogsBrokerReconnect(t *testing.T) {
	var buf syncBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	s, opts := testServer(t)
	cfg := testConfig(s.ClientURL())
	cfg.Timeout = MaxTimeout
	b, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	s.Shutdown()
	s.WaitForShutdown()
	restarted := startServer(t, opts)
	t.Cleanup(func() {
		restarted.Shutdown()
		restarted.WaitForShutdown()
	})
	awaitCondition(t, func() (bool, error) {
		out := buf.String()
		return strings.Contains(out, "status=disconnected") && strings.Contains(out, "status=reconnected"), nil
	})
	if strings.Contains(buf.String(), s.ClientURL()) {
		t.Fatalf("log leaks the server URL: %q", buf.String())
	}
}

// syncBuffer is a bytes.Buffer safe for NATS callback goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
