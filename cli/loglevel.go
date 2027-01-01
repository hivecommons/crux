package cli

import (
	"log/slog"

	"github.com/hivecommons/crux/telemetry"
)

// The --log-level default comes from telemetry.LogLevelEnvVar and is parsed
// by telemetry.ParseLogLevel, the parser every crux binary shares (crux#692).

// stderrLogger is the one slog text handler construction both the manager
// runtime (runtime.go) and `crux serve` (serve.go) write their operational
// records through. Both previously hardcoded LevelWarn here; the level now
// comes from e.logLevel, which Run resolves from --log-level / CRUX_LOG_LEVEL.
// The handler is wrapped in the telemetry bridge (hivecommons/crux#254): when
// the OTLP environment names a logs endpoint, each record also reaches the
// collector through the OTel logs signal; without one the bridge returns the
// text handler unchanged and stderr output is byte-for-byte what it was.
func (e *Env) stderrLogger() *slog.Logger {
	return slog.New(telemetry.SlogHandler("crux",
		slog.NewTextHandler(e.Stderr, &slog.HandlerOptions{Level: e.logLevel})))
}
