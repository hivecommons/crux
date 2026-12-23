package cli

import (
	"fmt"
	"log/slog"
	"strings"
)

// logLevelEnvVar names the environment default for --log-level: the level the
// stderr logger shared by the manager runtime and `crux serve` filters at.
// Without it (and without the flag) the level is warn, the behaviour crux
// shipped before the knob existed: Info-level operational records — watchdog
// liveness transitions, credential restorations, sandbox kick audit lines —
// were unconditionally discarded (hivecommons/crux#258).
const logLevelEnvVar = "CRUX_LOG_LEVEL"

// parseLogLevel normalises s (case-insensitive, surrounding space ignored) to
// the slog level the stderr handler filters at. Empty is LevelWarn, so the
// default path is byte-for-byte what the hardcoded handler did.
func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "warn":
		return slog.LevelWarn, nil
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (want debug, info, warn or error)", s)
	}
}

// stderrLogger is the one slog text handler construction both the manager
// runtime (runtime.go) and `crux serve` (serve.go) write their operational
// records through. Both previously hardcoded LevelWarn here; the level now
// comes from e.logLevel, which Run resolves from --log-level / CRUX_LOG_LEVEL.
func (e *Env) stderrLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(e.Stderr, &slog.HandlerOptions{Level: e.logLevel}))
}
