// The OTel logs signal (hivecommons/crux#254): an OTLP/HTTP LoggerProvider
// built under the same environment gating as the trace and metric pipelines,
// plus the bridge that carries crux's existing slog records through it. slog
// stays the application's logging API — no log call site changes — and the
// bridge is one-way plumbing: the collector sees exactly the records the
// process logs, while stderr output is unchanged.
package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
)

// Standard OpenTelemetry environment variables consulted for the logs signal;
// the exporter reads the rest of the OTEL_EXPORTER_OTLP_* family on its own.
const (
	envLogsEndpoint = "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"
	envLogsProtocol = "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL"
	envLogsExporter = "OTEL_LOGS_EXPORTER"
)

// bridgeScope names the instrumentation scope the bridged slog records are
// exported under.
const bridgeScope = "github.com/hivecommons/crux"

// newLogPipeline builds the OTLP/HTTP LoggerProvider for the logs signal.
// Everything but the resource comes from the standard OTel environment, read
// by the exporter itself.
func newLogPipeline(ctx context.Context, res *resource.Resource) (*sdklog.LoggerProvider, error) {
	exp, err := otlploghttp.New(ctx)
	if err != nil {
		return nil, err
	}
	return sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)),
		sdklog.WithResource(res),
	), nil
}

// bridge is the slog handler that exports through the LoggerProvider, or nil
// while no logs pipeline is active.
var (
	bridgeMu sync.RWMutex
	bridge   slog.Handler
)

// installSlogBridge makes lp the destination bridged slog records export
// through. clearSlogBridge removes it; Init's Shutdown does after flushing.
func installSlogBridge(lp *sdklog.LoggerProvider, version string) {
	opts := []otelslog.Option{otelslog.WithLoggerProvider(lp)}
	if v := strings.TrimSpace(version); v != "" {
		opts = append(opts, otelslog.WithVersion(v))
	}
	h := otelslog.NewHandler(bridgeScope, opts...)
	bridgeMu.Lock()
	bridge = h
	bridgeMu.Unlock()
}

func clearSlogBridge() {
	bridgeMu.Lock()
	bridge = nil
	bridgeMu.Unlock()
}

// SlogHandler returns the slog handler crux's loggers should be built on: h
// itself while no OTLP logs pipeline is active, and otherwise a handler that
// sends every record h accepts to both h and the LoggerProvider Init
// installed. h stays the gate — the base handler's level decides what is
// logged, so stderr output is unchanged and the collector sees exactly the
// records the process logs, levels included.
func SlogHandler(h slog.Handler) slog.Handler {
	bridgeMu.RLock()
	b := bridge
	bridgeMu.RUnlock()
	if b == nil {
		return h
	}
	return &fanoutHandler{base: h, otel: b}
}

// fanoutHandler sends each accepted record to the base handler and the OTel
// bridge.
type fanoutHandler struct {
	base slog.Handler
	otel slog.Handler
}

func (f *fanoutHandler) Enabled(ctx context.Context, l slog.Level) bool {
	// The base handler stays the gate (see SlogHandler): a record the
	// process would not log is not exported either.
	return f.base.Enabled(ctx, l)
}

func (f *fanoutHandler) Handle(ctx context.Context, r slog.Record) error {
	// Clone before the base handler sees r, so the bridge receives the
	// record as logged even if the base handler mutates it.
	c := r.Clone()
	return errors.Join(f.base.Handle(ctx, r), f.otel.Handle(ctx, c))
}

func (f *fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &fanoutHandler{base: f.base.WithAttrs(attrs), otel: f.otel.WithAttrs(attrs)}
}

func (f *fanoutHandler) WithGroup(name string) slog.Handler {
	return &fanoutHandler{base: f.base.WithGroup(name), otel: f.otel.WithGroup(name)}
}
