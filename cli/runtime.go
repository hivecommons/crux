package cli

import (
	"os"
	"path/filepath"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/agent"
	"github.com/hivecommons/crux/config"
)

// uidMapName is the per-work-dir UID map. cmd/hive uses the entrypoint's
// /data path; standalone the map almost never exists, which the manager
// handles by running every agent as the invoking user.
const uidMapName = "uid-map.json"

// newManagerRuntime is the one place the CLI constructs *agent.Manager. It
// mirrors cmd/hive's bootAgents minimum: the enabled definitions, a logger
// and a ProjectContext; none of the governor, GitHub or dashboard wiring.
// The work dir is read by the manager from HIVE_WORK_DIR, which
// globalOptions.resolve has already exported. The logger is e.stderrLogger,
// so --log-level / CRUX_LOG_LEVEL governs it like every other handler.
func (e *Env) newManagerRuntime(defs map[string]config.AgentConfig, project crux.ProjectContext) crux.Runtime {
	logger := e.stderrLogger()
	uidMap := filepath.Join(os.Getenv(envWorkDir), uidMapName)
	return agent.AsRuntime(agent.NewManagerWithOptions(defs, logger, project, agent.WithUIDMapPath(uidMap)))
}
