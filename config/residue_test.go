package config

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// The residue tests close the below-floor functions the gate baselined
// (crux#595): accessors and validators their own package's suite never
// called, plus the untested branches inside four it did
// (SandboxEnvAllowlist, cloneSandboxOverride, OriginLabelForAgent and
// OriginLabelDescription).

func ptr[T any](v T) *T { return &v }

// --- advisor_roles.go ---

func TestAdvisorSupportedBackend(t *testing.T) {
	for _, tc := range []struct {
		backend string
		want    bool
	}{
		{AdvisorClaudeBackend, true},
		{AdvisorOMPBackend, true},
		{AdvisorCopilotBackend, true},
		{AdvisorCodexBackend, true},
		{" OMP ", true},
		{"Claude", true},
		{"", false},
		{"openai", false},
	} {
		if got := AdvisorSupportedBackend(tc.backend); got != tc.want {
			t.Errorf("AdvisorSupportedBackend(%q) = %v, want %v", tc.backend, got, tc.want)
		}
	}
}

// --- agent_config.go ---

func TestHeadlessTurnsEnabled(t *testing.T) {
	if (AgentConfig{}).HeadlessTurnsEnabled() {
		t.Error("unset headless_turns must be off")
	}
	off := false
	if (AgentConfig{HeadlessTurns: &off}).HeadlessTurnsEnabled() {
		t.Error("explicit false must be off")
	}
	on := true
	if !(AgentConfig{HeadlessTurns: &on}).HeadlessTurnsEnabled() {
		t.Error("explicit true must be on")
	}
}

// --- agent_runtime.go ---

func TestSandboxEnvAllowlist(t *testing.T) {
	global := AgentSandboxConfig{EnvAllowlist: []string{"HIVE_A", "HIVE_B"}}
	own := []string{"OWN_A"}

	var nilAgent *AgentConfig
	for _, tc := range []struct {
		name   string
		agent  *AgentConfig
		global AgentSandboxConfig
		want   []string
	}{
		{"nil agent", nilAgent, global, global.EnvAllowlist},
		{"no sandbox block", &AgentConfig{}, global, global.EnvAllowlist},
		{"empty own allowlist inherits global", &AgentConfig{Sandbox: &AgentSandboxOverride{}}, global, global.EnvAllowlist},
		{"own allowlist wins", &AgentConfig{Sandbox: &AgentSandboxOverride{EnvAllowlist: own}}, global, own},
		{"no global either", &AgentConfig{Sandbox: &AgentSandboxOverride{}}, AgentSandboxConfig{}, nil},
	} {
		got := tc.agent.SandboxEnvAllowlist(tc.global)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: allowlist = %v, want %v", tc.name, got, tc.want)
		}
	}

	// The returned slice is a copy: a caller appending to it must not be
	// able to mutate the agent's or the global's allowlist.
	agent := &AgentConfig{Sandbox: &AgentSandboxOverride{EnvAllowlist: own}}
	got := agent.SandboxEnvAllowlist(global)
	got = append(got, "MUTATED")
	if len(got) != 2 || got[0] != "OWN_A" || got[1] != "MUTATED" {
		t.Fatalf("appending to the result gave %v, want [OWN_A MUTATED]", got)
	}
	if len(agent.Sandbox.EnvAllowlist) != 1 || agent.Sandbox.EnvAllowlist[0] != "OWN_A" {
		t.Fatalf("mutating the result changed the agent's allowlist: %v", agent.Sandbox.EnvAllowlist)
	}
	if len(global.EnvAllowlist) != 2 || global.EnvAllowlist[0] != "HIVE_A" {
		t.Fatalf("mutating the result changed the global allowlist: %v", global.EnvAllowlist)
	}
}

// The resolution order itself is pinned by TestEffectiveSandboxTimeoutS in
// sandbox_timeout_test.go through the getenv seam; this closes the exported
// wrapper's own residue by exercising it against the real environment.
func TestEffectiveSandboxTimeoutSReadsTheEnvironment(t *testing.T) {
	t.Setenv(AgentSandboxTimeoutEnv, "300")
	if got := (&AgentConfig{}).EffectiveSandboxTimeoutS(AgentSandboxConfig{}); got != 300 {
		t.Errorf("env fallback = %d, want 300", got)
	}
	if got := (&AgentConfig{Sandbox: &AgentSandboxOverride{TimeoutS: 120}}).EffectiveSandboxTimeoutS(AgentSandboxConfig{}); got != 120 {
		t.Errorf("per-agent override = %d, want 120", got)
	}
	t.Setenv(AgentSandboxTimeoutEnv, "not-a-number")
	if got := (&AgentConfig{}).EffectiveSandboxTimeoutS(AgentSandboxConfig{}); got != DefaultSandboxTimeoutS {
		t.Errorf("invalid env = %d, want the default %d", got, DefaultSandboxTimeoutS)
	}
}

func TestEffectiveFallbackHold(t *testing.T) {
	if got := (RotationConfig{}).EffectiveFallbackHold(); got != time.Hour {
		t.Errorf("default fallback hold = %v, want 1h", got)
	}
	if got := (RotationConfig{FallbackHoldS: -1}).EffectiveFallbackHold(); got != time.Hour {
		t.Errorf("negative fallback hold = %v, want the 1h default", got)
	}
	if got := (RotationConfig{FallbackHoldS: 90}).EffectiveFallbackHold(); got != 90*time.Second {
		t.Errorf("fallback hold = %v, want 90s", got)
	}
}

func TestHasEnabledChannel(t *testing.T) {
	off := false
	on := true
	a := &AgentConfig{Channels: []ChannelConfig{
		{Type: ChannelTypeKick},
		{Type: ChannelTypeMention, Enabled: &off},
	}}
	if !a.HasEnabledChannel(ChannelTypeKick) {
		t.Error("kick defaults to enabled")
	}
	if a.HasEnabledChannel(ChannelTypeMention) {
		t.Error("a disabled mention channel must not count")
	}
	if a.HasEnabledChannel("nope") {
		t.Error("an unknown channel type must not match")
	}
	if (&AgentConfig{}).HasEnabledChannel(ChannelTypeKick) {
		t.Error("no channels must match nothing")
	}
	b := &AgentConfig{Channels: []ChannelConfig{{Type: ChannelTypeMention, Enabled: &on}}}
	if !b.HasEnabledChannel(ChannelTypeMention) {
		t.Error("an explicitly enabled mention channel must count")
	}
}

func TestModeIsOperatorOwned(t *testing.T) {
	if !(AgentConfig{ModeOwner: FieldOwnerOperator}).ModeIsOperatorOwned() {
		t.Error("operator-owned mode must report true")
	}
	for _, owner := range []string{FieldOwnerPack, FieldOwnerSpec, ""} {
		if (AgentConfig{ModeOwner: owner}).ModeIsOperatorOwned() {
			t.Errorf("ModeOwner %q must not be operator-owned", owner)
		}
	}
}

// --- agent_sandbox_block.go ---

func TestSandboxMaxConcurrent(t *testing.T) {
	if got := (AgentSandboxConfig{}).SandboxMaxConcurrent(); got != DefaultSandboxMaxConcurrent {
		t.Errorf("default max concurrent = %d, want %d", got, DefaultSandboxMaxConcurrent)
	}
	if got := (AgentSandboxConfig{MaxConcurrent: -2}).SandboxMaxConcurrent(); got != DefaultSandboxMaxConcurrent {
		t.Errorf("negative max concurrent = %d, want the default", got)
	}
	if got := (AgentSandboxConfig{MaxConcurrent: 9}).SandboxMaxConcurrent(); got != 9 {
		t.Errorf("max concurrent = %d, want 9", got)
	}
}

func TestSandboxFailedWorkspaceRetention(t *testing.T) {
	want := time.Duration(DefaultSandboxFailedWorkspaceRetentionS) * time.Second
	if got := (AgentSandboxConfig{}).SandboxFailedWorkspaceRetention(); got != want {
		t.Errorf("default retention = %v, want %v", got, want)
	}
	if got := (AgentSandboxConfig{FailedWorkspaceRetentionS: 120}).SandboxFailedWorkspaceRetention(); got != 120*time.Second {
		t.Errorf("retention = %v, want 120s", got)
	}
}

func TestValidateVenvCacheDir(t *testing.T) {
	for _, tc := range []struct {
		dir  string
		bad  bool
		want string // substring of the error, "" for valid
	}{
		{"", false, ""},
		{"   ", false, ""},
		{"/var/cache/hive-venv", false, ""},
		{"/var/cache/hive-venv/agents/sandboxier", false, ""}, // shares the prefix but is not inside the tree
		{"var/cache", true, "absolute path"},
		{"/data/agents/sandbox", true, "protected sandbox workspace tree"},
		{"/data/agents/sandbox/", true, "protected sandbox workspace tree"},
		{"/data/agents/sandbox/job-42", true, "protected sandbox workspace tree"},
	} {
		err := ValidateVenvCacheDir(tc.dir)
		switch {
		case tc.bad && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("ValidateVenvCacheDir(%q) = %v, want it to name %q", tc.dir, err, tc.want)
		case !tc.bad && err != nil:
			t.Errorf("ValidateVenvCacheDir(%q) = %v, want nil", tc.dir, err)
		}
	}
}

func TestCloneSandboxOverrideFallsBackToAShallowCopy(t *testing.T) {
	in := &AgentSandboxOverride{Image: "spyre-img", EnvAllowlist: []string{"A"}}
	t.Cleanup(func() {
		sandboxOverrideMarshal, sandboxOverrideUnmarshal = json.Marshal, json.Unmarshal
	})

	sandboxOverrideMarshal = func(any) ([]byte, error) { return nil, errors.New("boom") }
	got := cloneSandboxOverride(in)
	if got == nil || got.Image != "spyre-img" || len(got.EnvAllowlist) != 1 {
		t.Fatalf("marshal fallback = %+v, want a shallow copy of the input", got)
	}

	sandboxOverrideMarshal = json.Marshal
	sandboxOverrideUnmarshal = func([]byte, any) error { return errors.New("boom") }
	got = cloneSandboxOverride(in)
	if got == nil || got.Image != "spyre-img" || len(got.EnvAllowlist) != 1 {
		t.Fatalf("unmarshal fallback = %+v, want a shallow copy of the input", got)
	}
}

// --- cli_memory.go ---

func TestCLIMemoryConfigAccessors(t *testing.T) {
	var nilCfg *CLIMemoryConfig
	if nilCfg.AutoMemoryEnabled() || nilCfg.ClearMemoryOnKick() || nilCfg.DrainMemoryToKnowledge() || nilCfg.DrainMemoryOnWrite() {
		t.Error("a nil cli_memory block must leave every switch off")
	}
	off := false
	on := true
	disabled := &CLIMemoryConfig{AutoMemory: &off}
	if disabled.AutoMemoryEnabled() {
		t.Error("auto_memory: false must be off")
	}
	if disabled.ClearMemoryOnKick() || disabled.DrainMemoryToKnowledge() || disabled.DrainMemoryOnWrite() {
		t.Error("a block with only auto_memory set must leave the other switches off")
	}
	base := &CLIMemoryConfig{AutoMemory: &on, ClearOnKick: true, DrainToKnowledge: true, DrainOnWrite: true}
	if !base.AutoMemoryEnabled() {
		t.Error("auto_memory: true must be on")
	}
	if !base.ClearMemoryOnKick() {
		t.Error("clear_on_kick must be on")
	}
	if !base.DrainMemoryToKnowledge() {
		t.Error("drain_to_knowledge must be on")
	}
	if !base.DrainMemoryOnWrite() {
		t.Error("drain_on_write needs drain_to_knowledge, both set here")
	}
	// DrainOnWrite alone is not enough: it only drains what DrainToKnowledge
	// converts.
	writeOnly := &CLIMemoryConfig{DrainOnWrite: true}
	if writeOnly.DrainMemoryOnWrite() {
		t.Error("drain_on_write without drain_to_knowledge must be off")
	}
}

func TestCLIMemoryConfigIsZero(t *testing.T) {
	if !(CLIMemoryConfig{}).IsZero() {
		t.Error("an empty cli_memory block must be zero")
	}
	for _, cfg := range []CLIMemoryConfig{
		{AutoMemory: ptr(true)},
		{ClearOnKick: true},
		{DrainToKnowledge: true},
		{DrainOnWrite: true},
	} {
		if cfg.IsZero() {
			t.Errorf("%+v must not be zero", cfg)
		}
	}
}

// --- experimenter.go ---

func TestExperimenterRole(t *testing.T) {
	var nilAgent *AgentConfig
	if nilAgent.IsExperimenter() {
		t.Error("a nil agent is no experimenter")
	}
	if nilAgent.ExperimentEngine() != "" {
		t.Error("a nil agent runs no engine")
	}
	plain := &AgentConfig{Engine: "nous"}
	if plain.IsExperimenter() || plain.ExperimentEngine() != "" {
		t.Error("a non-experimenter's engine must not resolve")
	}
	exp := &AgentConfig{Role: RoleExperimenter}
	if !exp.IsExperimenter() {
		t.Error("role: experimenter must report the role")
	}
	if got := exp.ExperimentEngine(); got != DefaultExperimentEngine {
		t.Errorf("absent engine = %q, want the default %q", got, DefaultExperimentEngine)
	}
	named := &AgentConfig{Role: RoleExperimenter, Engine: " Nous "}
	if got := named.ExperimentEngine(); got != "nous" {
		t.Errorf("engine = %q, want %q trimmed and lower-cased", got, "nous")
	}
}

// --- image_pull_secrets.go ---

func TestValidateImagePullSecrets(t *testing.T) {
	if err := ValidateImagePullSecrets(nil); err != nil {
		t.Fatalf("nil list = %v, want nil", err)
	}
	if err := ValidateImagePullSecrets([]string{"regcred", "other-2.name"}); err != nil {
		t.Fatalf("valid names = %v, want nil", err)
	}
	if err := ValidateImagePullSecrets([]string{strings.Repeat("a", maxPullSecretNameLen)}); err != nil {
		t.Fatalf("a name at the length limit = %v, want nil", err)
	}
	tooMany := make([]string, MaxJobImagePullSecrets+1)
	if err := ValidateImagePullSecrets(tooMany); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("overlong list = %v, want the bound error", err)
	}
	for _, name := range []string{"NotAName", "-nope", strings.Repeat("a", maxPullSecretNameLen+1)} {
		err := ValidateImagePullSecrets([]string{name})
		if err == nil || !strings.Contains(err.Error(), "not a valid name") {
			t.Errorf("%q = %v, want the Secret-name error", name, err)
		}
	}
}

// --- origin_labels.go ---

func TestOriginLabelForAgent(t *testing.T) {
	for _, tc := range []struct {
		agent string
		want  string
	}{
		{"scanner", "agent/scanner"},
		{"Scanner-2", "agent/scanner"}, // a materialised replica maps to its base lane
		{"agent/guide", "agent/guide"}, // an already-canonical lane label
		{"new-lane", "origin/new-lane"},
		{"", ""},
		{"Bad Name!", ""},
	} {
		if got := OriginLabelForAgent(tc.agent); got != tc.want {
			t.Errorf("OriginLabelForAgent(%q) = %q, want %q", tc.agent, got, tc.want)
		}
	}
}

func TestOriginLabelDescription(t *testing.T) {
	for _, source := range KnownOriginSources() {
		desc, ok := OriginLabelDescription(OriginLabel(source))
		if !ok || desc == "" {
			t.Errorf("OriginLabelDescription(origin/%s) = %q, %v; want a known description", source, desc, ok)
		}
		if len(desc) > GitHubLabelDescriptionMax {
			t.Errorf("origin/%s description is %d runes, over GitHub's %d cap", source, len(desc), GitHubLabelDescriptionMax)
		}
	}
	for _, label := range []string{"", "kind/bug", "agent/scanner", "origin/scanner", "origin/not-a-source"} {
		if _, ok := OriginLabelDescription(label); ok {
			t.Errorf("OriginLabelDescription(%q) reported a description for a non-source label", label)
		}
	}
}

// --- repeat_failure.go ---

func TestRepeatFailureConfigDefaults(t *testing.T) {
	var nilCfg *RepeatFailureConfig
	if nilCfg.IsEnabled() {
		t.Error("a nil repeat_failure block is off")
	}
	if got := nilCfg.EffectiveThreshold(); got != DefaultRepeatFailureThreshold {
		t.Errorf("nil threshold = %d, want %d", got, DefaultRepeatFailureThreshold)
	}
	if got := nilCfg.EffectiveWindow(); got != DefaultRepeatFailureWindowS*time.Second {
		t.Errorf("nil window = %v, want %ds", got, DefaultRepeatFailureWindowS)
	}
	if got := nilCfg.EffectiveNoDataAfter(); got != DefaultRepeatFailureNoDataAfterS*time.Second {
		t.Errorf("nil no-data-after = %v, want %ds", got, DefaultRepeatFailureNoDataAfterS)
	}
	if got := nilCfg.EffectiveExclude(); strings.Join(got, ",") != strings.Join(DefaultRepeatFailureExclude(), ",") {
		t.Errorf("nil exclude = %v, want the defaults", got)
	}

	cfg := &RepeatFailureConfig{Threshold: -3, WindowS: 0, NoDataAfterS: -1}
	if got := cfg.EffectiveThreshold(); got != DefaultRepeatFailureThreshold {
		t.Errorf("negative threshold = %d, want the default", got)
	}
	if got := cfg.EffectiveWindow(); got != DefaultRepeatFailureWindowS*time.Second {
		t.Errorf("zero window = %v, want the default", got)
	}
	if got := cfg.EffectiveNoDataAfter(); got != DefaultRepeatFailureNoDataAfterS*time.Second {
		t.Errorf("negative no-data-after = %v, want the default", got)
	}

	set := &RepeatFailureConfig{Enabled: true, Threshold: 9, WindowS: 30, NoDataAfterS: 45, Exclude: []string{"make"}}
	if !set.IsEnabled() {
		t.Error("enabled: true must be on")
	}
	if got := set.EffectiveThreshold(); got != 9 {
		t.Errorf("threshold = %d, want 9", got)
	}
	if got := set.EffectiveWindow(); got != 30*time.Second {
		t.Errorf("window = %v, want 30s", got)
	}
	if got := set.EffectiveNoDataAfter(); got != 45*time.Second {
		t.Errorf("no-data-after = %v, want 45s", got)
	}
	got := set.EffectiveExclude()
	if len(got) != 1 || got[0] != "make" {
		t.Fatalf("exclude = %v, want [make]", got)
	}
	got[0] = "mutated"
	if set.Exclude[0] != "make" {
		t.Error("mutating the effective exclude changed the config's list")
	}
}

func TestDefaultRepeatFailureExcludeIsFresh(t *testing.T) {
	first := DefaultRepeatFailureExclude()
	want := strings.Join(first, ",")
	first[0] = "mutated"
	if got := strings.Join(DefaultRepeatFailureExclude(), ","); got != want {
		t.Fatalf("default exclude changed to %q after a mutation; want %q", got, want)
	}
}

// --- session_recycle.go ---

func TestSessionRecycleConfigIsZero(t *testing.T) {
	if !(SessionRecycleConfig{}).IsZero() {
		t.Error("an empty session_recycle block must be zero")
	}
	for _, cfg := range []SessionRecycleConfig{
		{Enabled: ptr(true)},
		{MaxRSSMB: 512},
		{MaxAge: time.Minute},
		{MinIdle: time.Second},
	} {
		if cfg.IsZero() {
			t.Errorf("%+v must not be zero", cfg)
		}
	}
}

func TestSessionRecycleConfigEffective(t *testing.T) {
	var nilCfg *SessionRecycleConfig
	e := nilCfg.Effective()
	if e.MaxRSSMB != DefaultSessionRecycleMaxRSSMB || e.MaxAge != DefaultSessionRecycleMaxAge || e.MinIdle != DefaultSessionRecycleMinIdle {
		t.Fatalf("nil block defaults = %+v", e)
	}
	if e.Enabled == nil || !*e.Enabled {
		t.Error("a nil block defaults to enabled")
	}
	if !nilCfg.IsEnabled() {
		t.Error("a nil block must report the policy on")
	}

	off := false
	e = (&SessionRecycleConfig{Enabled: &off}).Effective()
	if e.Enabled == nil || *e.Enabled {
		t.Error("an explicit false must survive Effective")
	}
	if (&SessionRecycleConfig{Enabled: &off}).IsEnabled() {
		t.Error("an explicit false must disable the policy")
	}

	// Zero and negative fields take the defaults; set fields survive.
	e = (&SessionRecycleConfig{MaxRSSMB: 512, MaxAge: -time.Hour, MinIdle: 0}).Effective()
	if e.MaxRSSMB != 512 {
		t.Errorf("max_rss_mb = %d, want 512 kept", e.MaxRSSMB)
	}
	if e.MaxAge != DefaultSessionRecycleMaxAge {
		t.Errorf("negative max_age = %v, want the default", e.MaxAge)
	}
	if e.MinIdle != DefaultSessionRecycleMinIdle {
		t.Errorf("zero min_idle = %v, want the default", e.MinIdle)
	}
	on := true
	if !(&SessionRecycleConfig{Enabled: &on}).IsEnabled() {
		t.Error("an explicit true must enable the policy")
	}
}

// --- standby.go ---

func TestStandbyConfigResolvers(t *testing.T) {
	var nilBlock *StandbyConfig
	if nilBlock.IsStandbyEnabled() {
		t.Error("a nil standby block is off")
	}
	if got := nilBlock.StandbyFloor(); got != StandbyDefaultFloor {
		t.Errorf("nil floor = %q, want %q", got, StandbyDefaultFloor)
	}
	if got := nilBlock.StandbyDailyCap(); got != 0 {
		t.Errorf("nil daily cap = %d, want 0", got)
	}
	if nilBlock.StandbyFailoverOnDegraded() {
		t.Error("a nil standby block never fails over on degraded")
	}
	if nilBlock.StandbyParity() {
		t.Error("a nil standby block never shares a healthy lane")
	}
	if nilBlock.StandbyKickFailover() {
		t.Error("a nil standby block never hands a kick's work to standby")
	}
	if (&StandbyConfig{Enabled: false}).IsStandbyEnabled() {
		t.Error("enabled: false must be off")
	}
	if !(&StandbyConfig{Enabled: true}).IsStandbyEnabled() {
		t.Error("enabled: true must be on")
	}
	if (&StandbyConfig{Enabled: true}).StandbyFailoverOnDegraded() {
		t.Error("failover_on_degraded must default off, like auto_dispatch")
	}
	if !(&StandbyConfig{Enabled: true, FailoverOnDegraded: true}).StandbyFailoverOnDegraded() {
		t.Error("failover_on_degraded: true must be on")
	}
	if (&StandbyConfig{Enabled: true}).StandbyParity() {
		t.Error("parity must default off, like failover_on_degraded")
	}
	if !(&StandbyConfig{Enabled: true, Parity: true}).StandbyParity() {
		t.Error("parity: true must be on")
	}
	if (&StandbyConfig{Enabled: true}).StandbyKickFailover() {
		t.Error("kick_failover must default off, like parity")
	}
	if !(&StandbyConfig{Enabled: true, KickFailover: true}).StandbyKickFailover() {
		t.Error("kick_failover: true must be on")
	}

	for _, tc := range []struct {
		cap  int
		want int
	}{
		{-3, 0},
		{0, 0},
		{5, 5},
		{standbyDailyCapMax + 1, standbyDailyCapMax},
	} {
		if got := (&StandbyConfig{DailyCapPerContributor: tc.cap}).StandbyDailyCap(); got != tc.want {
			t.Errorf("daily cap %d = %d, want %d", tc.cap, got, tc.want)
		}
	}

	for _, tc := range []struct {
		floor string
		want  string
	}{
		{"", StandbyDefaultFloor},
		{"   ", StandbyDefaultFloor},
		{" t2 ", StandbyTierT2},
		{"T3", StandbyTierT3},
		{"odd-tier", "ODD-TIER"}, // normalised spelling only; validation is elsewhere
	} {
		if got := (&StandbyConfig{MinModelCapability: tc.floor}).StandbyFloor(); got != tc.want {
			t.Errorf("floor %q = %q, want %q", tc.floor, got, tc.want)
		}
	}
}

func TestNormalizeStandbyTier(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"  ", ""},
		{"t2", "T2"},
		{"  t3  ", "T3"},
		{"unknown", "UNKNOWN"},
	} {
		if got := NormalizeStandbyTier(tc.in); got != tc.want {
			t.Errorf("NormalizeStandbyTier(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// --- trajectory_config.go ---

func TestNormalizedReasoningEffort(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"  ", ""},
		{" None ", "none"},
		{"HIGH", "high"},
	} {
		if got := (TrajectoryConfig{ReasoningEffort: tc.in}).NormalizedReasoningEffort(); got != tc.want {
			t.Errorf("NormalizedReasoningEffort(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
