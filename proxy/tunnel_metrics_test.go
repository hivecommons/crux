package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/agent"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// tunnelTestMeter swaps the package's global tunnel instruments for a manual
// reader, mirroring the translator metrics test.
func tunnelTestMeter(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newTunnelMetrics(mp.Meter(instrumentationName))
	prev := globalTunnelMetrics
	globalTunnelMetrics = func() tunnelMetrics { return m }
	t.Cleanup(func() {
		globalTunnelMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// tunnelPoint is one collected data point: a counter value or a histogram
// observation count, with its attributes.
type tunnelPoint struct {
	metric string
	attrs  map[string]string
	value  int64
	count  uint64
}

func collectTunnelPoints(t *testing.T, reader *sdkmetric.ManualReader) []tunnelPoint {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var pts []tunnelPoint
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			switch data := mt.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					pts = append(pts, tunnelPoint{metric: mt.Name, attrs: tunnelAttrsOf(dp.Attributes), value: dp.Value})
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					pts = append(pts, tunnelPoint{metric: mt.Name, attrs: tunnelAttrsOf(dp.Attributes), count: dp.Count})
				}
			}
		}
	}
	return pts
}

func tunnelAttrsOf(set attribute.Set) map[string]string {
	out := map[string]string{}
	for iter := set.Iter(); iter.Next(); {
		kv := iter.Attribute()
		out[string(kv.Key)] = kv.Value.AsString()
	}
	return out
}

// tunnelPointsWith returns the collected points for one metric name.
func tunnelPointsWith(t *testing.T, reader *sdkmetric.ManualReader, name string) []tunnelPoint {
	t.Helper()
	var out []tunnelPoint
	for _, pt := range collectTunnelPoints(t, reader) {
		if pt.metric == name {
			out = append(out, pt)
		}
	}
	return out
}

// assertBoundedAttrs fails when a point carries anything beyond the bounded
// kind/outcome/error_class (or reason) attributes: never an agent name, host,
// SNI, path or URL (#242).
func assertBoundedAttrs(t *testing.T, pt tunnelPoint, want map[string]string) {
	t.Helper()
	if len(pt.attrs) != len(want) {
		t.Errorf("%s attributes = %v, want exactly %v", pt.metric, pt.attrs, want)
	}
	for k, v := range want {
		if got, ok := pt.attrs[k]; !ok || got != v {
			t.Errorf("%s attributes = %v, want %s=%q", pt.metric, pt.attrs, k, v)
		}
	}
	for _, forbidden := range []string{"agent", "host", "sni", "path", "url", "target", "model"} {
		if _, ok := pt.attrs[forbidden]; ok {
			t.Errorf("%s carries forbidden attribute %q", pt.metric, forbidden)
		}
	}
}

// TestTunnelMetricsTransparentDialFailure: a transparent tunnel whose upstream
// cannot be dialled records exactly one leg — kind=transparent,
// outcome=upstream_dial_failed with the bounded dial error class — on both the
// counter and the duration histogram, and nothing else.
func TestTunnelMetricsTransparentDialFailure(t *testing.T) {
	reader := tunnelTestMeter(t)
	const host = "example.invalid"
	if NeedsInspection(host) {
		t.Fatalf("test premise: %q must not be an inspected host", host)
	}
	p := newAttributionProxy(t, nil)
	p.tunnelDial = func(string) (net.Conn, error) { return nil, errors.New("test: unreachable") }
	pool := x509.NewCertPool()
	pool.AddCert(p.caX509)
	_, done := runTransparentTLS(t, p, host, &tls.Config{ServerName: host, RootCAs: pool})
	waitDone(t, done)

	want := map[string]string{
		"kind":        tunnelKindTransparent,
		"outcome":     tunnelOutcomeUpstreamDialFailed,
		"error_class": dialErrOther,
	}
	counts := tunnelPointsWith(t, reader, tunnelCountMetric)
	if len(counts) != 1 {
		t.Fatalf("tunnel count points = %d, want 1: %+v", len(counts), counts)
	}
	assertBoundedAttrs(t, counts[0], want)
	if counts[0].value != 1 {
		t.Errorf("tunnel count value = %d, want 1", counts[0].value)
	}
	durations := tunnelPointsWith(t, reader, tunnelDurationMetric)
	if len(durations) != 1 {
		t.Fatalf("tunnel duration points = %d, want 1: %+v", len(durations), durations)
	}
	assertBoundedAttrs(t, durations[0], want)
	if durations[0].count != 1 {
		t.Errorf("tunnel duration observations = %d, want 1", durations[0].count)
	}
	if blocked := tunnelPointsWith(t, reader, blockedCountMetric); len(blocked) != 0 {
		t.Errorf("blocked points = %+v, want none — a dial failure is not a policy refusal", blocked)
	}
}

// TestTunnelMetricsConnectTunnelEstablished: a CONNECT to a non-inspected host
// that relays records one established connect leg.
func TestTunnelMetricsConnectTunnelEstablished(t *testing.T) {
	reader := tunnelTestMeter(t)
	p := newTestProxy()
	p.allowPrivateForward = true // the tunnel target under test is a loopback listener
	p.inference = newInferenceRouter()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("tunnel response"))
	}()

	clientConn, proxyClient := net.Pipe()
	defer clientConn.Close()
	handlerDone := make(chan struct{})
	addr := ln.Addr().String()
	req, _ := http.NewRequest(http.MethodConnect, "http://"+addr, nil)
	req.Host = addr
	go func() {
		defer close(handlerDone)
		p.handleConnectDirect(proxyClient, req)
	}()

	line, _ := bufio.NewReader(clientConn).ReadString('\n')
	if !strings.Contains(line, "200") {
		t.Fatalf("CONNECT status line = %q, want 200", line)
	}
	_ = proxyClient.Close()
	_ = clientConn.Close()
	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("handleConnectDirect did not return")
	}

	counts := tunnelPointsWith(t, reader, tunnelCountMetric)
	if len(counts) != 1 {
		t.Fatalf("tunnel count points = %d, want 1: %+v", len(counts), counts)
	}
	assertBoundedAttrs(t, counts[0], map[string]string{
		"kind":    tunnelKindConnect,
		"outcome": tunnelOutcomeEstablished,
	})
}

// TestTunnelMetricsPlainForward: a refused plain forward records one refused
// leg (and no blocked request — a loopback destination is a client
// misconfiguration, not a policy refusal), a relayed one records ok.
func TestTunnelMetricsPlainForward(t *testing.T) {
	t.Run("refused loopback destination", func(t *testing.T) {
		reader := tunnelTestMeter(t)
		p := newTestProxy()
		req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:9/", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		clientConn, proxyClient := net.Pipe()
		defer clientConn.Close()
		defer proxyClient.Close()
		handlerDone := make(chan struct{})
		go func() {
			defer close(handlerDone)
			p.forwardPlainDirect(proxyClient, req)
		}()
		resp, err := http.ReadResponse(bufio.NewReader(clientConn), req)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 for a loopback destination", resp.StatusCode)
		}
		_ = resp.Body.Close()
		_ = clientConn.Close()
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
			t.Fatal("forwardPlainDirect did not return")
		}
		counts := tunnelPointsWith(t, reader, tunnelCountMetric)
		if len(counts) != 1 {
			t.Fatalf("tunnel count points = %d, want 1: %+v", len(counts), counts)
		}
		assertBoundedAttrs(t, counts[0], map[string]string{
			"kind":    tunnelKindPlainForward,
			"outcome": tunnelOutcomeRefused,
		})
		if blocked := tunnelPointsWith(t, reader, blockedCountMetric); len(blocked) != 0 {
			t.Errorf("blocked points = %+v, want none — loopback is not counted against the caller", blocked)
		}
	})
	t.Run("relayed upstream answer", func(t *testing.T) {
		reader := tunnelTestMeter(t)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("upstream response"))
		}))
		defer upstream.Close()

		p := newTestProxy()
		p.allowPrivateForward = true // the httptest upstream listens on loopback
		clientConn, proxyClient := net.Pipe()
		defer clientConn.Close()
		defer proxyClient.Close()

		req, _ := http.NewRequest(http.MethodGet, upstream.URL+"/test", nil)
		handlerDone := make(chan struct{})
		go func() {
			defer close(handlerDone)
			p.forwardPlainDirect(proxyClient, req)
		}()
		resp, err := http.ReadResponse(bufio.NewReader(clientConn), nil)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
			t.Fatal("forwardPlainDirect did not return")
		}
		counts := tunnelPointsWith(t, reader, tunnelCountMetric)
		if len(counts) != 1 {
			t.Fatalf("tunnel count points = %d, want 1: %+v", len(counts), counts)
		}
		assertBoundedAttrs(t, counts[0], map[string]string{
			"kind":    tunnelKindPlainForward,
			"outcome": tunnelOutcomeOK,
		})
	})
}

// TestTunnelMetricsMITMRequest: one request relayed on an intercepted
// connection records one mitm leg — ok when relayed, blocked when a policy
// gate refuses it — and a blocked request also lands on the blocked counter
// with a bounded denial reason.
func TestTunnelMetricsMITMRequest(t *testing.T) {
	t.Run("blocked write", func(t *testing.T) {
		reader := tunnelTestMeter(t)
		p := newTestProxy()

		clientConn, proxyClient := net.Pipe()
		upstreamConn, proxyUpstream := net.Pipe()
		defer clientConn.Close()
		defer upstreamConn.Close()
		handlerDone := make(chan struct{})
		go func() {
			defer close(handlerDone)
			p.proxyHTTP(proxyClient, proxyUpstream, "scanner", agent.ModeAdvisory, agent.AgentCapabilities{})
		}()

		fmt.Fprintf(clientConn, "POST /repos/org/repo/issues HTTP/1.1\r\nHost: api.github.com\r\nContent-Length: 2\r\n\r\n{}")
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := upstreamConn.Read(buf); err != nil {
					return
				}
			}
		}()

		resp, err := http.ReadResponse(bufio.NewReader(clientConn), nil)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		// The denial body is connection-close delimited (no Content-Length),
		// so read it under a deadline: the bytes arrive immediately and the
		// deadline only ends the read. Reading the body matters — the
		// handler's response write must succeed for the leg to finish as
		// blocked rather than as a client error.
		_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		_ = clientConn.SetReadDeadline(time.Time{})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (body %q)", resp.StatusCode, body)
		}
		_ = clientConn.Close()
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
			t.Fatal("proxyHTTP did not return")
		}

		counts := tunnelPointsWith(t, reader, tunnelCountMetric)
		if len(counts) != 1 {
			t.Fatalf("tunnel count points = %d, want 1: %+v", len(counts), counts)
		}
		assertBoundedAttrs(t, counts[0], map[string]string{
			"kind":    tunnelKindMITMRequest,
			"outcome": tunnelOutcomeBlocked,
		})
		blocked := tunnelPointsWith(t, reader, blockedCountMetric)
		if len(blocked) != 1 {
			t.Fatalf("blocked points = %d, want 1: %+v", len(blocked), blocked)
		}
		reason := blocked[0].attrs["reason"]
		if reason == "" || reason == blockedReasonUnspecified {
			t.Errorf("blocked reason = %q, want a specific denial code", reason)
		}
		if reason == "scanner" || len(blocked[0].attrs) != 1 {
			t.Errorf("blocked attributes = %v, want exactly one bounded reason", blocked[0].attrs)
		}
	})
	t.Run("relayed read", func(t *testing.T) {
		reader := tunnelTestMeter(t)
		p := newTestProxy()

		clientConn, proxyClient := net.Pipe()
		upstreamConn, proxyUpstream := net.Pipe()
		defer clientConn.Close()
		defer upstreamConn.Close()
		handlerDone := make(chan struct{})
		go func() {
			defer close(handlerDone)
			p.proxyHTTP(proxyClient, proxyUpstream, "scanner", agent.ModeAdvisory, agent.AgentCapabilities{})
		}()

		req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/org/repo", nil)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = req.Write(clientConn) }()
		go func() {
			upReq, err := http.ReadRequest(bufio.NewReader(upstreamConn))
			if err != nil {
				return
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Proto:      "HTTP/1.1",
				ProtoMajor: 1,
				ProtoMinor: 1,
				Header:     make(http.Header),
				Body:       http.NoBody,
				Request:    upReq,
			}
			_ = resp.Write(upstreamConn)
		}()

		resp, err := http.ReadResponse(bufio.NewReader(clientConn), nil)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		_ = clientConn.Close()
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
			t.Fatal("proxyHTTP did not return")
		}

		counts := tunnelPointsWith(t, reader, tunnelCountMetric)
		if len(counts) != 1 {
			t.Fatalf("tunnel count points = %d, want 1: %+v", len(counts), counts)
		}
		assertBoundedAttrs(t, counts[0], map[string]string{
			"kind":    tunnelKindMITMRequest,
			"outcome": tunnelOutcomeOK,
		})
	})
}

// TestBlockedRequestCounterExportsReason: the in-memory per-agent tally is
// now exported, with the denial reason as a bounded enum and never the agent
// name. A caller without a code falls back to "unspecified".
func TestBlockedRequestCounterExportsReason(t *testing.T) {
	reader := tunnelTestMeter(t)
	p := newTestProxy()
	p.countViolation("scanner", DenyReasonMode)
	p.recordViolation("scanner", "POST", "/repos/owner/repo/issues")

	blocked := tunnelPointsWith(t, reader, blockedCountMetric)
	if len(blocked) != 2 {
		t.Fatalf("blocked points = %d, want 2: %+v", len(blocked), blocked)
	}
	byReason := map[string]int64{}
	for _, pt := range blocked {
		if len(pt.attrs) != 1 {
			t.Errorf("blocked attributes = %v, want exactly one reason", pt.attrs)
		}
		byReason[pt.attrs["reason"]] = pt.value
	}
	if byReason[DenyReasonMode] != 1 {
		t.Errorf("blocked[%s] = %d, want 1", DenyReasonMode, byReason[DenyReasonMode])
	}
	if byReason[blockedReasonUnspecified] != 1 {
		t.Errorf("blocked[%s] = %d, want 1", blockedReasonUnspecified, byReason[blockedReasonUnspecified])
	}
	if _, ok := byReason["scanner"]; ok {
		t.Error("blocked counter carries an agent name as its reason")
	}
}

// TestTunnelSpansServerKindAndErrorStatus: the tunnel path emits server spans
// an agent-side failure can be correlated with (#242). An infrastructure
// failure (upstream dial) marks the span an error; a policy refusal does not.
func TestTunnelSpansServerKindAndErrorStatus(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})

	const host = "example.invalid"
	p := newAttributionProxy(t, nil)
	p.tunnelDial = func(string) (net.Conn, error) { return nil, errors.New("test: unreachable") }
	pool := x509.NewCertPool()
	pool.AddCert(p.caX509)
	_, done := runTransparentTLS(t, p, host, &tls.Config{ServerName: host, RootCAs: pool})
	waitDone(t, done)

	plainP := newTestProxy()
	plainReq, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:9/", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	plainClient, plainProxySide := net.Pipe()
	defer plainClient.Close()
	defer plainProxySide.Close()
	plainDone := make(chan struct{})
	go func() {
		defer close(plainDone)
		plainP.forwardPlainDirect(plainProxySide, plainReq)
	}()
	plainResp, err := http.ReadResponse(bufio.NewReader(plainClient), plainReq)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if plainResp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a loopback destination", plainResp.StatusCode)
	}
	_ = plainResp.Body.Close()
	_ = plainClient.Close()
	select {
	case <-plainDone:
	case <-time.After(5 * time.Second):
		t.Fatal("forwardPlainDirect did not return")
	}

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2 (transparent_tls, plain_forward)", len(spans))
	}
	byName := map[string]int{}
	for _, sp := range spans {
		byName[sp.Name]++
		if sp.SpanKind != trace.SpanKindServer {
			t.Errorf("span %q kind = %v, want server", sp.Name, sp.SpanKind)
		}
	}
	if byName["transparent_tls"] != 1 || byName["plain_forward"] != 1 {
		t.Fatalf("span names = %v, want one transparent_tls and one plain_forward", byName)
	}
	for _, sp := range spans {
		switch sp.Name {
		case "transparent_tls":
			if sp.Status.Code != codes.Error {
				t.Errorf("transparent_tls span status = %v, want error — the upstream dial failed", sp.Status.Code)
			}
		case "plain_forward":
			if sp.Status.Code == codes.Error {
				t.Errorf("plain_forward span status = %v, want unset — a policy refusal is not the proxy failing", sp.Status.Code)
			}
		}
	}
}
