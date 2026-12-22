package cli

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/agent"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/telemetry"
)

// uidMapName is the per-work-dir UID map. cmd/hive uses the entrypoint's
// /data path; standalone the map almost never exists, which the manager
// handles by running every agent as the invoking user.
const uidMapName = "uid-map.json"

// stderrLogger is the CLI's one logger construction: the warn-level text
// handler on stderr, wrapped in telemetry.SlogHandler. The wrap is the
// identity while telemetry.Init installed no OTLP logs pipeline, so stderr
// output is unchanged; when OTEL_EXPORTER_OTLP_* names an endpoint the
// records also export through the LoggerProvider (hivecommons/crux#254).
func stderrLogger(w io.Writer) *slog.Logger {
	return slog.New(telemetry.SlogHandler(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})))
}

// newManagerRuntime is the one place the CLI constructs *agent.Manager. It
// mirrors cmd/hive's bootAgents minimum: the enabled definitions, a logger
// and a ProjectContext; none of the governor, GitHub or dashboard wiring.
// The work dir is read by the manager from HIVE_WORK_DIR, which
// globalOptions.resolve has already exported.
func newManagerRuntime(defs map[string]config.AgentConfig, project crux.ProjectContext) crux.Runtime {
	logger := stderrLogger(os.Stderr)
	uidMap := filepath.Join(os.Getenv(envWorkDir), uidMapName)
	return agent.AsRuntime(agent.NewManagerWithOptions(defs, logger, project, agent.WithUIDMapPath(uidMap)))
}
