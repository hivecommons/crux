package checkout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestCreateOutcome(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, outcomeCreated},
		{fmt.Errorf("%w: %w: request asks for 9 bytes, this server allows at most 5", ErrBadRequest, ErrAboveCeiling), outcomeAboveCeiling},
		{fmt.Errorf("%w: commit must be a full 40-hex SHA", ErrBadRequest), outcomeBadRequest},
		{fmt.Errorf("%w: repository matches none of the allowed prefixes", ErrForbidden), outcomeRepoRefused},
		{fmt.Errorf("%w: clone: exit status 128", ErrGit), outcomeGitError},
		{fmt.Errorf("%w: requested abc, worktree is at def", ErrMismatch), outcomeSHAMismatch},
		{fmt.Errorf("%w: clone and worktree measure 9001 bytes, cap is 5", ErrTooLarge), outcomeTooLarge},
		{fmt.Errorf("%w: measuring the tree: no du", ErrUnsupported), outcomeUnsupported},
		{errors.New("write record: disk full"), outcomeError},
	}
	for _, tc := range cases {
		if got := createOutcome(tc.err); got != tc.want {
			t.Errorf("createOutcome(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// The instruments export one duration point and one outcome count per call,
// labelled by exactly the outcome — no repo URL, owner or commit id may leak
// in as an attribute.
func TestCreateMetricsRecordBoundedAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	m := newCreateMetrics(mp.Meter(instrumentationName))

	m.record(2*time.Second, nil)
	m.record(time.Millisecond, fmt.Errorf("%w: repository matches none of the allowed prefixes", ErrForbidden))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	okSet := attribute.NewSet(attrOutcome.String(outcomeCreated))
	refusedSet := attribute.NewSet(attrOutcome.String(outcomeRepoRefused))
	want := map[attribute.Distinct]bool{
		okSet.Equivalent():      true,
		refusedSet.Equivalent(): true,
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
			switch data := m.Data.(type) {
			case metricdata.Histogram[float64]:
				if m.Unit != "s" {
					t.Errorf("%s unit = %q, want s", m.Name, m.Unit)
				}
				for _, dp := range data.DataPoints {
					if !want[dp.Attributes.Equivalent()] || dp.Count != 1 {
						t.Errorf("%s point %v count=%d unexpected", m.Name, dp.Attributes.ToSlice(), dp.Count)
					}
				}
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					if !want[dp.Attributes.Equivalent()] || dp.Value != 1 {
						t.Errorf("%s point %v value=%d unexpected", m.Name, dp.Attributes.ToSlice(), dp.Value)
					}
				}
			default:
				t.Errorf("%s: unexpected data type %T", m.Name, m.Data)
			}
		}
	}
	for _, name := range []string{createDurationMetric, createOutcomeMetric} {
		if !seen[name] {
			t.Errorf("metric %s not exported", name)
		}
	}
}

// useTestCreateTracer routes the package tracer at an in-memory exporter for
// the test's lifetime. Create resolves otel.Tracer per call, so swapping the
// global provider is enough.
func useTestCreateTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})
	return exp
}

// useTestCreateMetrics routes globalCreateMetrics at a manual reader for the
// test's lifetime.
func useTestCreateMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newCreateMetrics(mp.Meter(instrumentationName))
	prev := globalCreateMetrics
	globalCreateMetrics = func() createMetrics { return m }
	t.Cleanup(func() {
		globalCreateMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// Service.Create opens a span that covers the whole operation (so a slow
// clone is in flight, not silent) and records the bounded outcome on both
// the span and the metrics.
func TestCreateOpensSpanAndRecordsOutcome(t *testing.T) {
	repo, shas := fixtureRepo(t)
	svc := newTestService(t, repo, nil)
	exp := useTestCreateTracer(t)
	reader := useTestCreateMetrics(t)
	ctx := context.Background()

	if _, err := svc.Create(ctx, Request{Repo: repo, Commit: shas[0], Owner: "tracer"}); err != nil {
		t.Fatal(err)
	}
	// Off-allowlist: refused before any clone, labelled repo_refused.
	if _, err := svc.Create(ctx, Request{Repo: "https://evil.example/x.git", Commit: shas[0], Owner: "tracer"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("off-allowlist Create = %v", err)
	}

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	var ok, refused *tracetest.SpanStub
	for i, span := range spans {
		if span.Name != spanCreateName {
			t.Fatalf("span name = %q, want %q", span.Name, spanCreateName)
		}
		attrs := attribute.NewSet(span.Attributes...)
		outcomeAttr, _ := attrs.Value(attrOutcome)
		switch outcomeAttr.AsString() {
		case outcomeCreated:
			ok = &spans[i]
		case outcomeRepoRefused:
			refused = &spans[i]
		}
	}
	if ok == nil || refused == nil {
		t.Fatalf("span outcomes = %v, want one %q and one %q", spans, outcomeCreated, outcomeRepoRefused)
	}
	if refused.Status.Code != codes.Error || refused.Status.Description != outcomeRepoRefused {
		t.Errorf("refused span status = %v %q, want error %q", refused.Status.Code, refused.Status.Description, outcomeRepoRefused)
	}
	for _, span := range spans {
		if strings.Contains(fmt.Sprint(span.Attributes), "evil.example") || strings.Contains(fmt.Sprint(span.Attributes), shas[0]) {
			t.Errorf("span %q carries unbounded attributes: %v", span.Name, span.Attributes)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if data, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range data.DataPoints {
					dpAttrs := attribute.NewSet(dp.Attributes.ToSlice()...)
					outAttr, _ := dpAttrs.Value(attrOutcome)
					out := outAttr.AsString()
					if dp.Value != 1 {
						t.Errorf("%s outcome %q counted %d, want 1", m.Name, out, dp.Value)
					}
					got[out]++
				}
			}
		}
	}
	if got[outcomeCreated] != 1 || got[outcomeRepoRefused] != 1 || len(got) != 2 {
		t.Errorf("outcomes = %v, want exactly one created and one repo_refused", got)
	}
}

// The destructive cap eviction leaves a server-side record even with no
// provider registered: one slog Warn naming the checkout and the measurement.
func TestCapEvictionWarns(t *testing.T) {
	repo, shas := fixtureRepo(t)
	svc := newTestService(t, repo, nil)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	_, err := svc.Create(context.Background(), Request{Repo: repo, Commit: shas[0], Owner: "loud", MaxBytes: 1})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over-cap Create = %v", err)
	}
	line := buf.String()
	for _, want := range []string{"level=WARN", "evicted checkout during size-cap enforcement", "max_bytes=1"} {
		if !strings.Contains(line, want) {
			t.Errorf("eviction log %q missing %q", line, want)
		}
	}
	// The evicted id names the record, and the measured bytes are the ones
	// that went over the cap.
	if !strings.Contains(line, "id=chk_") || !strings.Contains(line, "bytes=") {
		t.Errorf("eviction log %q names neither the checkout id nor the measurement", line)
	}
	// A checkout that lands under the cap is business as usual: no warn.
	buf.Reset()
	if _, err := svc.Create(context.Background(), Request{Repo: repo, Commit: shas[0], Owner: "loud"}); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("under-cap Create warned: %q", buf.String())
	}
}
