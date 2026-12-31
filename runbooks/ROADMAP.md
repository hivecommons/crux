# Crux Roadmap: Four Mechanisms, Domain-Neutral

Status: proposal for discussion. The Go signatures below are sketches of the
public contract, not shipped API. Names, field sets and package paths may
change before implementation.

Since this was written, all four mechanisms have shipped in this module as
root packages, not under `core/`: `effectledger`, `audit`, the `Profile`
types in `sandbox` (`sandbox/profile.go`) and `gate`. The "Shipped as" column
of the table below names each one. Their APIs differ from the sketches in
places, so read the package documentation (`go doc ./effectledger` from a
checkout, and so on) for the shipped contract. The in-repo example consumer is `examples/effectdemo/`, not
`examples/plainstore/`. The genericity checks this document promised now
exist, adapted to that shipped layout rather than to `core/` (crux#225,
decision taken by hive: option A of that issue — adopt the checks for the
root packages): CI's `genericity` job runs
`.github/scripts/check-neutral-vocabulary.sh` and
`.github/scripts/check-mechanism-deps.sh`, and the additive-only versioning
rule is written policy in CONTRIBUTING.md ("The mechanism contract") — and,
since crux#251, CI-enforced as well (see "The stability bar" below). The
enforcement paragraphs below name the as-shipped scope. The rules and
admission test below are otherwise the proposal as written. The sequencing
gate the proposal opened with ("do not widen the surface yet" until a
post-split soak completed) is retired here, taking option A of crux#450 —
see "Sequencing".

This is a planning document, not a runbook. It lives under `runbooks/`
alongside the operational guides. Since the module sync was retired (#192,
2026-12-14) this repository maintains its own documentation: `docs/` holds
the module reference (`MODULE.md`), the `crux serve` and lanes contract
pages, and the research notes. Nothing in the tree is replaced by a sync.

## Why this roadmap

Crux today is the agent runtime extracted from Hive: it supervises agents,
feeds them work, runs them in tmux sessions, containers and Kubernetes jobs,
supports several agent CLIs, and ships the proxy, tool-approval and sandbox
primitives that Hive wires together. That answers "how does an agent run and
get work?" It does not yet answer the four questions every governed agent
system has to answer once an agent can reach the outside world:

1. Did the external write happen, and is it safe to try again?
2. Can someone verify what happened after the fact, without trusting the
   process that wrote the record?
3. Can an untrusted workload be launched with a known isolation boundary in
   one call?
4. Can a caller put ordered checks in front of and behind an action and get
   an observable verdict, without adopting a workflow engine?

The owner's direction is that Crux takes on these four mechanisms while
staying domain-neutral. A mechanism is a reusable capability with a contract.
A policy is a decision about a particular domain. Crux will own the first and
never the second. Hive keeps owning the policies and remains the complete
control-plane example (see the last section).

The four mechanisms are independent. Each can ship, be versioned and be
adopted on its own. None of them requires the other three.

## The four mechanisms

| Mechanism | Where the reference implementation lives in Hive | Target package | Shipped as |
| --- | --- | --- | --- |
| Effect ledger and write-back gate | `src/pkg/convergence/mutation` | `core/effect` | `effectledger` |
| Audit chain | `src/pkg/auditchain` | `core/audit` | `audit` |
| Sandbox and secret isolation profiles | `src/crux/sandbox`, `src/crux/kubejob` | `core/sandbox` | `sandbox` (`profile.go`) |
| Generic gate pipeline | `src/crux/toolapprove` | `core/gate` | `gate` |

### 1. Effect ledger and write-back gate

**Purpose.** Make an external write crash-safe and idempotent. Before the
write, Crux records the intent and a stable idempotency key. After the write,
it records the outcome. When the process dies or the network fails in a way
that leaves the result ambiguous, the effect is marked Unknown, and the ledger
refuses to retry it until a caller-supplied Reconciler establishes the
authoritative external state. A definite refusal is marked NotApplied and may
be retried. An applied effect is never attempted again. This is the Unknown
operation class: the failure mode where "it might have happened" is worse
than "it did not happen".

**Contract.**

```go
// Package effect records intent before an external write and settles the
// outcome after it, so a crash or an ambiguous failure can be retried safely.
package effect

import (
	"context"
	"errors"
	"time"
)

// Kind names a class of external write. It is caller-defined; the core
// assigns no meaning to any particular value.
type Kind string

// Effect is one logical external write.
type Effect struct {
	Kind           Kind
	Target         string // caller-defined locator, opaque to the core
	Payload        []byte // canonical request body the adapter will send
	IdempotencyKey string // stable for the logical operation
}

// Outcome is what the ledger knows about an effect.
type Outcome int

const (
	NotApplied Outcome = iota // safe to attempt
	Applied                   // settled; never attempt again
	Unknown                   // attempted, external state not established
)

// Result is the settled record of one effect.
type Result struct {
	Outcome    Outcome
	Provenance string // adapter-defined evidence for operators
}

// Observed is authoritative external state, read by a Reconciler.
type Observed struct {
	Applied    bool
	Provenance string
}

// Reconciler is supplied by the caller. It is the only part that knows how
// to ask a particular external system whether an effect landed.
type Reconciler interface {
	Observe(ctx context.Context, e Effect) (Observed, error)
	Resolve(ctx context.Context, e Effect, o Observed) (Result, error)
}

// ErrRefused marks a definite refusal: the external system answered and the
// effect certainly did not happen. Any other error is treated as Unknown.
var ErrRefused = errors.New("effect refused")

// Ledger stores intent and outcomes. Implementations must be crash-safe:
// a returned success means the record survives a process restart.
type Ledger interface {
	Begin(ctx context.Context, e Effect) (prior Result, settled bool, err error)
	Settle(ctx context.Context, e Effect, r Result) error
	Unresolved(ctx context.Context, olderThan time.Time) ([]Record, error)
}

// Record is one journal entry.
type Record struct {
	Effect  Effect
	Result  Result
	Attempt int
	At      time.Time
}

// JSONLLedger is the default Ledger: one fsynced JSON object per line, with
// the idempotency key as the index. It is a single-writer log.
func NewJSONLLedger(path string) (*JSONLLedger, error)

// Do runs an effect through the ledger: Begin, resolve a prior outcome,
// call write only when the effect is safe to attempt, then Settle.
func Do(ctx context.Context, l Ledger, r Reconciler, e Effect, write func(context.Context) (Result, error)) (Result, error)
```

**Semantics.**

- `Begin` is called before `write`. If the key is already settled Applied,
  `Do` returns the prior result and does not call `write`.
- If the key is Unknown, `Do` calls `r.Observe`. An applied observation is
  resolved as Applied and returned. A not-applied observation is resolved as
  NotApplied and the write is retried once.
- If `Observe` fails or no Reconciler is available, the effect stays Unknown
  and `Do` returns an error. It never blind-retries an Unknown effect.
- `write` returning `ErrRefused` settles NotApplied. Any other error after
  the request may have been sent, including a timeout, a connection reset or
  a server error, settles Unknown.
- `Unresolved` is the operator and repair surface. A caller can list what is
  stuck and reconcile it out of band.
- The core has no notion of a forge, a repository, an issue or a pull
  request. Hive's GitHub effects become an adapter that maps its vocabulary
  onto `Kind`, `Target`, `Payload` and `IdempotencyKey`.

### 2. Audit chain

**Purpose.** Make an append-only record tamper-evident and verifiable
offline. Every entry carries the actor, the subject, the action, the
timestamp, the previous entry's hash and its own hash. Editing a row breaks
its hash. Dropping, inserting or reordering rows breaks the next row's
previous hash and sequence. A verifier reads the file with no network and no
Crux code beyond the verifier, and reports the first break.

**Contract.**

```go
// Package audit appends hash-chained records and verifies them offline.
package audit

import (
	"context"
	"time"
)

// Entry is one chained record. The JSON names are the on-disk contract.
type Entry struct {
	Seq       uint64    `json:"seq"`
	Actor     string    `json:"actor"`
	Subject   string    `json:"subject"`
	Action    string    `json:"action"`
	Timestamp time.Time `json:"timestamp"`
	PrevHash  string    `json:"prev_hash,omitempty"`
	Hash      string    `json:"hash"`
}

// Sink appends entries and reads them back in order.
type Sink interface {
	Append(ctx context.Context, e Entry) (Entry, error)
	Entries(ctx context.Context, fromSeq uint64) (Iterator, error)
}

type Iterator interface {
	Next() (Entry, bool, error)
	Close() error
}

// FileSink is the default Sink: an fsynced JSON Lines file, one entry per
// line, opened for append only.
func NewFileSink(path string) (*FileSink, error)

// Verify replays a chain and reports the first break.
func Verify(ctx context.Context, it Iterator) (Report, error)

type Report struct {
	Entries uint64
	Head    Entry
	Broken  *Break
}

type Break struct {
	Seq    uint64
	Reason string
}
```

**Semantics.**

- `Hash` is SHA-256 over the RFC 8785 (JCS) canonical form of the entry with
  `hash` removed, so field order and JSON escaping do not matter. The first
  entry has an empty `PrevHash`.
- `Actor`, `Subject` and `Action` are opaque strings. The core does not
  define roles, tiers or review states.
- The chain is tamper-evident, not tamper-proof. A writer that controls the
  file can rebuild the whole chain. To detect truncation of the newest rows,
  publish the head (the sequence and hash of the latest entry) somewhere the
  writer cannot rewrite, on a schedule. Crux defines the head type; where it
  is published is the caller's choice.
- `FileSink` is the default. A sink backed by an external log is an adapter,
  not part of the core.
- Entries pass through the caller's redaction before `Append`. The core
  stores what it is given and never resolves a secret.

### 3. Sandbox and secret isolation profiles

**Purpose.** Finish the profile contract so that launching an untrusted
workload with a known isolation boundary is one call. A profile is
declarative data: the runtime kind (process, container or Kubernetes job),
the image and command, mounts, the network policy, the secret sources and
the resource limits. Runtime adapters translate it to podman, Docker, a
process or a job. Crux does not know what a lane, a team or a repository is;
it knows a process, a container and a job.

**Contract.**

```go
// Package sandbox declares isolation profiles and launches them through a
// runtime adapter.
package sandbox

import (
	"context"
	"time"
)

// RuntimeKind is where the workload runs.
type RuntimeKind string

const (
	RuntimeProcess   RuntimeKind = "process"
	RuntimeContainer RuntimeKind = "container"
	RuntimeJob       RuntimeKind = "job"
)

// Profile is declarative isolation data. It carries no statement about what
// the workload is or why it runs.
type Profile struct {
	Name    string
	Runtime RuntimeKind
	Image   string   // container and job only
	Command []string // argv, never a shell string
	Env     []EnvVar
	Mounts  []Mount
	Network NetworkPolicy
	Secrets []SecretSource
	Limits  Limits
}

type EnvVar struct {
	Name  string
	Value string // empty means resolve from Secrets
}

type Mount struct {
	Source   string
	Target   string
	ReadOnly bool
}

type NetworkMode string

const (
	NetworkNone      NetworkMode = "none"
	NetworkAllowlist NetworkMode = "allowlist"
	NetworkOpen      NetworkMode = "open"
)

type NetworkPolicy struct {
	Mode       NetworkMode
	AllowHosts []string // host or host:port; no URLs
}

// SecretSource says where a secret comes from. The value is resolved at
// launch, passed to the workload, and never logged or written back.
type SecretSource struct {
	Name string
	Kind SecretKind
	Ref  string
}

type SecretKind string

const (
	SecretEnv  SecretKind = "env"
	SecretFile SecretKind = "file"
	SecretRef  SecretKind = "ref"
)

type Limits struct {
	CPUs        float64
	MemoryBytes int64
	PIDs        int
	Timeout     time.Duration
}

// SecretProvider resolves a SecretSource at launch. Adapters implement it;
// the core ships none that reads a particular secret store.
type SecretProvider interface {
	Resolve(ctx context.Context, s SecretSource) (string, error)
}

// Launcher is a runtime adapter. Process, container and job launchers
// implement it; the core never imports their SDKs.
type Launcher interface {
	Start(ctx context.Context, p Profile) (Handle, error)
}

type Handle interface {
	Wait(ctx context.Context) (Exit, error)
	Stop(ctx context.Context) error
}

type Exit struct {
	Code int
	Err  error
}

// Option supplies the adapter and the secret provider for one launch.
type Option func(*launchConfig)

func WithLauncher(l Launcher) Option
func WithSecretProvider(p SecretProvider) Option

// Run validates p, resolves its secrets and starts it through the launcher
// supplied in opts. It never silently falls back to an unrestricted runtime.
func Run(ctx context.Context, p Profile, opts ...Option) (Handle, error)

// Untrusted returns a profile with the safe baseline: no network, a
// read-only root, no ambient environment, a process cap and a timeout.
func Untrusted(image string, command ...string) Profile
```

**The one-liner.**

```go
h, err := sandbox.Run(ctx, sandbox.Untrusted("agent:latest", "agent", "--flag"), sandbox.WithLauncher(l))
```

**Semantics.**

- `Untrusted` is the safe baseline and must be safe on every adapter. A
  caller relaxes it only by naming the capability it adds, for example an
  allowed host or a writable mount. No default starts looser.
- `NetworkNone` is the zero value. `NetworkAllowlist` accepts hosts and
  `host:port`, never URLs, and the adapter enforces it at the runtime
  boundary, not in the workload.
- `Secrets` are resolved by a `SecretProvider` and injected at launch. The
  profile, logs and the audit record carry the name and the source, never
  the value.
- `Handle.Stop` is idempotent. `Wait` returns the exit status after the
  workload and its runtime sandbox are gone.
- The existing `sandbox.LaunchSpec` is container-shaped and carries
  Hive-specific fields. It becomes an adapter input during the transition;
  it is not the public contract.

### 4. Generic gate pipeline

**Purpose.** Put ordered checks in front of and behind an action and get an
observable verdict. A caller supplies an Operation and a context, the
pipeline runs its Before hooks in order, the action runs only if every hook
allows it, and the After hooks run in reverse. Each hook returns Allow, Deny
or Hold with a reason. Crux owns ordering and composition. The caller owns
every policy decision. This is an interface only: there is no stage machine
and there are no named stages.

**Contract.**

```go
// Package gate composes ordered hooks around one operation. It decides
// nothing; every verdict comes from a caller-supplied Hook.
package gate

import "context"

// Operation is one action a caller wants to take. The core assigns no
// meaning to Verb or Target.
type Operation struct {
	Verb   string
	Target string
	Actor  string
	Fields map[string]string
}

// Verdict is the outcome of one hook.
type Verdict int

const (
	Deny Verdict = iota
	Hold
	Allow
)

type Decision struct {
	Verdict Verdict
	Reason  string
	Hook    string
}

// Hook is one ordered check. Before runs before the operation; After runs
// after it. Deny stops, Hold stops and hands the decision back to the
// caller, Allow continues.
type Hook interface {
	Name() string
	Before(ctx context.Context, op Operation) (Decision, error)
	After(ctx context.Context, op Operation, result Result) (Decision, error)
}

type Result struct {
	Outcome string
	Detail  []byte
}

// Pipeline runs hooks in order. Ordering and composition are Crux's;
// policy is the caller's.
type Pipeline interface {
	Run(ctx context.Context, op Operation, fn func(context.Context) (Result, error)) (Result, []Decision, error)
}

// New builds a pipeline from hooks in execution order. With no hooks the
// pipeline denies every operation; AllowAll is the explicit no-policy form.
func New(hooks ...Hook) Pipeline

// NewObserved is New with an observer that receives every decision as it is
// made.
func NewObserved(observe func(Decision), hooks ...Hook) Pipeline

// AllowAll is an explicit pipeline that allows every operation. It exists
// for tests and for callers that genuinely have no policy.
func AllowAll() Pipeline
```

**Semantics.**

- Before hooks run in registration order. The first Deny or Hold stops the
  pipeline and the action does not run. The action runs only if every Before
  hook returns Allow.
- A hook error, or a verdict outside the closed set, is a Deny with the
  error as the reason. Nothing fails open.
- After hooks run in reverse registration order. An After hook can escalate
  to Deny; it cannot turn a Deny into an Allow.
- Every decision is emitted to the observer with the hook name, verdict and
  reason. The reason is caller-supplied and must already be free of secrets;
  the core does not log the operation's payload.
- Hooks are the only source of policy. The core ships no hook that knows
  what a repository, an approval, a role or a review is. The existing human
  gate service can be implemented as a Hook, but it is not the pipeline.
- Composition is structural: a caller can wrap a Pipeline in a Hook and pass
  it to another pipeline, so groups of checks compose without a registry of
  named steps and without a serialized workflow.

## Genericity rules as enforceable policy

The rules below are not aspirations. The vocabulary and dependency rules
each have a CI check that fails a pull request (the `genericity` job), and
the versioning rule is written policy in CONTRIBUTING.md that review
enforces, so a boundary violation cannot merge quietly.

### Vocabulary rule

Crux's public API contains no Hive vocabulary. The banned tokens are `kick`,
`clank`, `acmm`, `lane`, `stage`, `spoke` and `hive`, matched
case-insensitively in exported identifiers, exported struct field names and
string constants of the mechanism packages.

The module path `github.com/hivecommons/crux` and import paths are excluded;
the check looks at the API surface, not at the repository name.

Enforcement (as shipped, crux#225): a CI check
(`.github/scripts/check-neutral-vocabulary.sh`) scans the non-test source
of `effectledger/`, `audit/`, `gate/`, `sandbox/profile.go` and
`examples/effectdemo/` — the shipped mechanism surface, since there is no
`core/` directory. Tokens are matched as substrings, so compounds cannot
evade the gate (`HiveConfig`, `Kickoff` and `AuditAgentKicked` all fail);
comment lines and lines naming the module's own import path are the only
exemptions. The scan covers the whole non-test source, not just exported
names, which is stricter than the original sketch. The scoped surface is
clean today, so there is no baseline file: the allowance is zero, and words
elsewhere in the tree (`hivecap`, `kick.go`, `lanes/`, the rest of
`sandbox`) stay out of scope until their package is brought under the gate.

### Dependency rule

The mechanism packages import only the Go standard library. They import no
Hive package, no forge SDK, no cloud SDK, no Kubernetes client, no message
broker client and no model provider SDK. Adapters are separate optional
packages, for example `adapters/github`, `adapters/podman`,
`adapters/kubernetes`, and they may import whatever their system requires.
The mechanisms never import an adapter.

Enforcement (as shipped, crux#225): CI
(`.github/scripts/check-mechanism-deps.sh`) runs `go list -deps` over
`effectledger`, `audit` and `gate` and fails on any dependency outside the
standard library and this module. The example consumer
`examples/effectdemo` may additionally import the mechanism packages and
nothing else of this module. The sandbox mechanism is scoped to
`profile.go`, whose import block must be standard library only; the rest of
the `sandbox` package is the host runtime (openshell, grpc, substrate
adapters) the Profile types ride on, and importing any of it from
`profile.go` fails the gate. Because the Profile types ride on that host
runtime package, importing the sandbox mechanism from the example carries
the baggage of the package it lives in; the gate holds the example's own
import block to the mechanism list and tolerates in its dependency closure
only what the allowed mechanisms already bring with them, so the baggage
is the mechanism's, never a choice the example made. The module already
imports NATS, CEL, an OpenShell SDK and OpenTelemetry in the runtime,
serve and proxy packages; the mechanisms get a clean scope and do not
inherit those dependencies. Hive packages are never imported anywhere in
this module, and that stays true — enforced by the "Module is standalone"
step of the build job, which greps the whole tree.

### In-repo non-Hive example consumer

The leak guard is a small consumer that is deliberately not Hive-shaped:
as shipped it is `examples/effectdemo/` (the sketch named
`examples/plainstore/`), a service that gates one external write with a
size rule, launches it in a sandbox profile, runs it through the effect
ledger and records it in the audit chain. It imports only the mechanism
packages and the standard library and contains none of the banned words.
CI builds it and runs its tests, the vocabulary gate scans it, and the
dependency gate confines its own imports to the standard library plus the
mechanism packages.

Because the example is not Hive, a mechanism API that leaks a Hive concept
makes the example awkward or impossible to write. A change that requires
editing the example to accommodate Hive vocabulary is a boundary violation,
not a documentation update.

### Additive-only versioning

Within a release line, the public contract is additive only:

- New fields, new concrete methods, new optional interfaces and new packages
  may be added in a minor release.
- Adding a method to an existing exported interface is a breaking change.
  Capabilities are added as a separate optional interface that callers type
  assert, not by widening an interface they already implement.
- No exported symbol is removed or changed in place in a minor release.

Deprecation window: a deprecated symbol stays for at least two minor
releases and 90 days, whichever is longer. It carries a `// Deprecated:`
comment naming its replacement. Removal happens only in a major release, and
the release notes list every removal.

Enforcement (as shipped, crux#225; extended by crux#251): this rule is
written policy in CONTRIBUTING.md ("The mechanism contract") and, since
crux#251, a CI check: `.github/scripts/check-mechanism-api.sh` renders the
exported surface of the four mechanisms with `go doc`, compares it with the
last tagged release, and fails a pull request that removes or changes a
released line, or adds an unrecorded one. The deprecation window (how long a `// Deprecated:` symbol must survive)
and the rule against adding a method to an existing exported interface
stay review-enforced: the gate sees such a method as an ordinary addition.

## The stability bar: the v0 promise and v1.0

The four mechanisms are marketed as the supported third-party governance
API ([#224](https://github.com/hivecommons/crux/issues/224) recorded the
decision, PR #229 delivered the README pointer), which at v0.x
is a promise semver does not carry: a v0 module may break its consumers in
any release. Until a major version is justified, this bar stands in for it
(crux#251).

### The v0 stability promise (in force now)

Within the v0 line, the mechanism packages are held to the additive-only
contract above exactly as a 1.x line would be:

- No released exported symbol of `effectledger`, `audit`, `gate` or the
  `Profile` types in `sandbox/profile.go` is removed or changed in place,
  and no method is added to an existing exported interface, outside a
  major-version decision.
- Removals and in-place changes are enforced by CI, not by review alone:
  the `mechanism-api` job (`.github/scripts/check-mechanism-api.sh`)
  renders the exported surface of the four mechanisms with `go doc`,
  compares it with the last tagged release, and fails a pull request that
  loses or changes a released line or adds an unrecorded one.
  `runbooks/API-CHANGELOG.md` is the record: every addition and every
  removal has an entry there, and every release's notes embed it.
- A method added to an existing exported interface is the one clause the
  gate cannot tell apart: it sees the new method as an ordinary addition
  and passes it once it is recorded. That clause stays review-enforced:
  the reviewer of an `API-CHANGELOG.md` entry checks that the new line is
  not a method on an interface that already shipped.
- A breaking change before v1.0 is a maintainer decision, recorded on an
  issue, with every lost line listed in the changelog entry that ships it.
  The gate makes such a change impossible to miss, not impossible to make.

What v0 still honestly means: new mechanism packages may appear, and the
module as a whole (the runtime, the CLI, `crux serve`) follows ordinary
v0 semver and may break freely. The stability promise covers only the
four mechanism surfaces.

### The v1.0 bar

v1.0 is tagged for the mechanism packages when all of the following hold.
Until they do, the v0 promise above is the contract, and v1.0 is not owed
to a date:

1. **Second consumer.** The admission test's strictest row: a named
   consumer other than Hive and `examples/effectdemo` — a project, not a
   sketch — with a tracked commitment to adopt the mechanisms, recorded
   as an issue in this repository.
2. **A clean soak.** Two consecutive minor releases and 90 days,
   whichever is longer, in which the changelog records no breaking change
   to the mechanism surface — the same window a deprecation must outlive.
3. **Gates green throughout.** The genericity gates (vocabulary and
   dependencies), the API ratchet and the per-package coverage floors
   pass on every release in the soak, with no mechanism-package exception
   open.
4. **The record sustained.** Every minor release since the changelog
   started (v0.5.0) lists its mechanism API additions, and that practice
   has held for the whole soak.

The bar is evaluated at every minor release, and the outcome recorded in
that release's changelog section. For criterion 1 that outcome names the
date and result of the last second-consumer survey (the next section),
so the recorded answer says when adoption was last sought and what it
found — "sought and none found" — never merely that no consumer has
committed. That evaluation is a required step of
the release procedure (CONTRIBUTING.md, "Releases"): a release does not
ship without its `runbooks/API-CHANGELOG.md` section and the evaluation
outcome recorded in it, and a release that changed no mechanism surface
records that explicitly, so criterion 4 is checkable in the file rather
than remembered (crux#438). The record covers every minor since v0.5.0: v0.6.0
shipped before the practice landed (#306), so its section was added
retroactively. The working target for the first
evaluation is v0.8.0, three minors of runway from v0.5.0, and earlier if a
second consumer commits first. If a release arrives without the criteria
met, the v0 promise stays and the evaluation moves to the next minor.

### The second-consumer criterion is inbound-only

Criterion 1 is the only clause in the bar that cannot be satisfied by
releasing well: criteria 2–4 are the release discipline above doing its
job, while a second consumer is an external adoption event. Until
2026-12-29 the criterion's only mechanism was the README's standing
invitation to open an issue, so every evaluation would record it unmet
with nothing tracked able to change the answer — and the scope decisions
parked behind the same admission-test row, the "governed standalone"
preset ([#224](https://github.com/hivecommons/crux/issues/224)),
crux-owned config names ([#277](https://github.com/hivecommons/crux/issues/277)),
the proxy's generic policy seam ([#236](https://github.com/hivecommons/crux/issues/236))
and promoting the inference layer ("The inference layer stays
Hive-coupled plumbing", below), waited on an event nobody was working
toward ([#454](https://github.com/hivecommons/crux/issues/454)).

A bounded survey ran on 2026-12-29 (crux#454, option A): one pass over
the plausible candidates — the sibling hivecommons projects that already
run agent work, and known downstream users of crux's supervision. Every
candidate declined on fit and none committed, so there is no tracked
commitment to file an issue for; the [#444](https://github.com/hivecommons/crux/issues/444)
pattern has nothing to track. The declines, recorded here:

- **[spektacular](https://github.com/hivecommons/spektacular)** — the
  one sibling that both runs agent work in Go and has already evaluated
  the question: its Hive Commons reuse review
  ([spektacular#91](https://github.com/hivecommons/spektacular/issues/91),
  per-pair detail in
  [spektacular#100](https://github.com/hivecommons/spektacular/issues/100))
  concluded "no swap worth making today". Every crux package it compared
  against was a name-only or opposite-direction match, and none of the
  four mechanisms has a Spek counterpart — Spek drives local coding
  agents through its own state machine and does not journal or gate the
  agent's external writes, which is what the mechanisms are. The review
  predates the split (it found crux un-fetchable, "README only"); that
  blocker is gone — crux is now a tagged standalone module — but the fit
  verdicts are about surface shape, not fetchability, and stand.
  Declined, recorded there.
- **dibs** — runs no agent work: the agents work in the receiving
  Hive-managed repositories, and dibs's own writes are user-driven
  matchmaker actions, not governed agent effects. Not a mechanism
  consumer.
- **buzzsaw** — governs CI queue and runner policy, not agent external
  effects; its untrusted work runs on GitHub Actions and Tekton runners,
  not under a local sandbox profile. Declined on fit.
- **hive-demo** — excluded as first-consumer-shaped: it teaches Hive and
  the ACMM, so its consuming the mechanisms would be the first consumer
  consuming itself, not a second consumer.
- The remaining siblings either are not Go (`pluk`, `hotshot`,
  `promptargs`, `rationguard`, `quorum`, `vexa`, `quorum-companion`,
  `forager`, `skin-starter`) or run no agent work (`colony`,
  `benchmarks`, the sites and taps), so they cannot import the mechanism
  packages at all.
- **Downstream users of crux's supervision:** a GitHub code search for
  the module path `github.com/hivecommons/crux` in Go files returns only
  `hivecommons/hive` — the first consumer, on both its v7 pin and the
  frozen v6 copy — and this repository. No external downstream exists on
  publicly indexed GitHub.

What that settles, with the bar itself unchanged — [#251](https://github.com/hivecommons/crux/issues/251)
set it deliberately, and a survey that finds no candidate is not
evidence the criterion is unmeetable, only that it is unworked today:
**criterion 1 is inbound-only.** v1.0's arrival on it is not a project
work item anyone can pick up; the preset (#224) and the config renames
(#277) wait on inbound interest until a candidate appears. The survey is
re-run only when the candidate pool changes — a new sibling project runs
agent work in Go, or an issue in this repository records an inbound
commitment (the #444 pattern) — not on a calendar. Until then each
release's evaluation carries the 2026-12-29 outcome above: sought, and
none found.

### What v1.0 changes

Only the version number's meaning. The additive-only rule, the deprecation
window and the CI enforcement stay as they are; the difference is that
semver then carries what the v0 promise already enforces, and a consumer
can depend on the mechanism packages without reading this roadmap first.
Removals still happen only in a major release, still listed in the release
notes.

## Admission test for future extractions

A mechanism moves from Hive into Crux only when all four conditions hold. If
one fails, it stays in Hive until it does.

| Test | Question | Evidence |
| --- | --- | --- |
| Stable in Hive | Has it shipped unchanged for two release cycles of the Hive line that carries it? | Two tagged releases and no contract churn between them |
| No Hive-specific config | Does it run from plain values, with no Hive config key, file path or environment variable required? | The example consumer runs it with zero Hive imports |
| Independently testable | Do its tests import no Hive package and pass with `GOWORK=off`? | The package's own `go test ./...` in CI |
| Second consumer | Does a second consumer exist, or has one committed to adopt it? | A named consumer and a tracked commitment |

The test is deliberately strict. Extracting a mechanism that only Hive will
ever use moves code without widening the boundary, and it makes the core
carry a policy it cannot name.

## Non-goals

Crux does not take on any of the following. These are policies about how a
particular system is run, and they stay in Hive or in another control plane.

- **The stage machine and named stages.** No fixed sequence of named phases,
  no per-phase state, no phase registry. The gate pipeline is ordered hooks,
  not a workflow engine.
- **ACMM.** Not a mechanism; it is a specific assessment and campaign model.
- **Review ladders.** No reviewer roles, escalation levels or verdict
  schemas.
- **Merge pipelines.** No merge queue, soak window, merge method selection or
  branch policy.
- **Scheduling and claiming.** No assignment, lease, claim or ownership
  model for work.
- **The consolidator.** No policy for combining or deduplicating work.
- **Fleet and hub control planes.** No enrollment, heartbeat-driven fleet
  state, channel selection or cross-cluster control.
- **Anything that encodes how a repository is co-maintained.** Labels,
  trust tiers, contributor roles, approval rules, ownership files and
  co-maintenance workflow are out of scope, even when they are expressed as
  data.
- **Tenancy, quotas and multi-user auth.** One runtime has one owner. Crux
  has no tenants, per-caller identity on the admin socket or token, or
  per-caller quotas. A single-owner runtime keeps the auth surface small
  and auditable. Isolating tenants from each other is the job of a control
  plane such as Hive, which can run one Crux per owner. The one boundary
  Crux does draw inside a runtime is the `/v1/lanes` project credential:
  each lane request is authenticated against its project, and neither the
  unix socket nor the admin token grants lane access. That separates
  projects that share an owner's runtime. It is not multi-user auth, and it
  carries no quotas.

Crux may host a caller's policy as a Hook, a Reconciler, a SecretProvider or
a Launcher. It does not ship those policies as named concepts, and it does
not grow a configuration surface for them.

## The MITM proxy stays forge-specific

The `proxy` package is runtime-level wiring, not a mechanism. It mediates
GitHub, Linear and model inference as Hive wires it: `proxy/rules.go` maps
a GitHub API (method, path-pattern) to the minimum `AgentMode` on the
GitHub permission ladder, and `linear_rules.go` and
`tunnel_egress_policy.go` carry their own per-system rule sets. That shape
is a decision, not an omission, and this section is its record.

The staged split carried "generic tool policy for the MITM proxy (rules
are GitHub-shaped today)" as remaining work
([hivecommons/hive#14138](https://github.com/hivecommons/hive/issues/14138)),
and the spec issue spun out for it
([hivecommons/hive#14228](https://github.com/hivecommons/hive/issues/14228))
closed as completed during the October 2026 cutover cleanup with no spec
posted, so the thread was dropped without a decision. The decision is: the
proxy stays forge-specific, and a generic operation/principal policy seam
is not a crux work item. Third-party governance does not plug into the
proxy's rule engine; it composes the four mechanisms above, per the
decision on [#224](https://github.com/hivecommons/crux/issues/224) — a
forge that wants ordered checks in front of its writes implements them as
`gate.Hook`s, journals them through `effectledger` and records them in
`audit`.

The bar for revisiting this is the admission test's "Second consumer"
row: a named consumer with a tracked commitment to adopt proxy mediation
for a forge that is not GitHub or Linear. Until one exists, the seam stays
undefined
([#236](https://github.com/hivecommons/crux/issues/236)).

## The inference layer stays Hive-coupled plumbing

The multi-provider inference stack — `inference` (route resolution for
the gateway backends), `openrouter` (the scan-to-fund OAuth flow that
gets a scoped key), `watsonx` (the IBM Cloud API-key-to-IAM-token
exchange), `forgejwt` (Forgejo token minting), `inferencehealth` and
`provider_status.go` (gateway fault counters and their roll-up), and the
model catalogs (`claude_models.go`, `copilot_models.go`) — is
runtime-level wiring, like the proxy above, not a mechanism and not
supported surface. This section is the record of that decision
([#284](https://github.com/hivecommons/crux/issues/284), decision taken
by hive: option B of that issue).

Model routing is wired by Hive, and a plain `crux run` does not turn it
on. The routes exist because the host tells the proxy which upstream to
use for one agent (`SetInferenceRoute` / `ClearInferenceRoute`,
refreshed through `RefreshInferenceRoutes` and
`POST /v1/fleet/inference/refresh`), and
the provider credential exchanges run against Hive's accounts, with
long-lived provider keys on the custody path. The layer is therefore
outside every stability promise in this document: the additive-only
versioning rule, the vocabulary and dependency gates, and whatever
stability bar [#251](https://github.com/hivecommons/crux/issues/251)
sets all scope to `effectledger`, `audit`, `gate` and
`sandbox/profile.go` only.

What the layer does keep is its seams, because Hive wires through them:
the proxy's per-agent upstream (`proxy.InferenceRoute`, set per agent by
the host) and the provider token-exchange surfaces
(`openrouter`'s PKCE exchange, `watsonx.TokenMinter`, `forgejwt`'s
minting, `inference.ResolveGatewayAuth`). Those seams are wiring points,
not a contract: they may change shape between releases as the layer
moves, and no standalone caller can rely on them.

The bar for promotion is the admission test's "Second consumer" row
again: a named consumer that is not Hive, with a tracked commitment to
adopt crux's inference routing. When one exists, the layer gets the
contract page option A of #284 describes — what a standalone caller can
rely on for routing, logging in and token exchange — and folds into
whatever stability bar #251 has by then set for the four mechanisms.
Until then it stays plumbing.

## The task MCP stays Hive-coupled

The `taskmcp` package — the streamable-HTTP handler and wire types for the
`task_context`, `related_work`, `ci_health`, `context_bundle`,
`repo_conventions`, `dependencies`, `history` and `knowledge` tools — and the
agent wiring that gives the server to a launch are runtime-level wiring, like
the two layers above, not a mechanism and not supported surface. This section
is the record of that decision
([#491](https://github.com/hivecommons/crux/issues/491), option A of that
issue).

It is the transport for Hive's contributor-agent context. Hive mounts the
handler, implements `taskmcp.Provider`, authenticates callers and owns the data
served; nothing in crux mounts it, and a plain `crux run` does not turn it on.
Its wire types name assignments, claims, leases, hold and level-gate policy and
standby lanes, which "Non-goals" keeps out of crux. They are Hive's policy
crossing the wire: crux assigns, claims and leases nothing, and carrying these
shapes does not make them crux concepts.

The package is therefore outside every stability promise in this document: the
additive-only versioning rule, the vocabulary and dependency gates and the
stability bar all cover the four mechanisms only. The exported types, the
`Provider` interface and the wire shapes may change between releases. That does
not remove the capability Hive requires of a platform
([`platform-primitives.md`](../docs/platform-primitives.md), R35), and it does
not relax the launch token handling: scrubbing the token from pane text is a
safety behaviour, not an API promise.

Splitting a neutral MCP transport from Hive's data types (option B) and
promoting the package to supported surface (option C) were not taken: no second
consumer exists for either. The bar for revisiting this is the admission test's
"Second consumer" row: a named consumer that is not Hive, with a tracked
commitment to adopt the task MCP. The contract record is
[`docs/task-mcp.md`](../docs/task-mcp.md).

## Sequencing

This section originally opened with a gate: "Do not widen the surface yet."
Hive v7, the crux-based line, had to run its v6-to-v7 sync for a couple of
weeks before Crux took on new public contract; until that soak completed,
this roadmap would land as a document and as the example consumer only — no
behavior change, no adapter that pulls an ecosystem SDK into the core, and
no new exported surface beyond what the example needs.

That gate is retired per crux#450 (option A of that issue: declare the
post-split window over and retire the gate). The issue records a
recommendation, not a decision — it asks the maintainers to take one —
so the retirement stands on this change itself, merged; crux#450 is
where a maintainer who rules otherwise says so. The
staged split closed 2026-10-26
([hivecommons/hive#14138](https://github.com/hivecommons/hive/issues/14138))
and the module sync was retired 2026-12-14 (#192), but no record in this
roadmap, the README or any issue says the soak completed. None is coming
either: #255 asked how the v6-side sync stops, and the owner's update
there chose a standing preference over an end state — the option-B
freeze decided hours earlier enacted nothing (the hive pull request
that would have enforced it,
[hivecommons/hive#26580](https://github.com/hivecommons/hive/pull/26580),
closed without merging), v6 keeps its in-tree `src/crux` copy, and
developing crux in this repository first is preferred but not enforced.
A preference is not a soak signal.

Meanwhile the surface the gate held back widened anyway, with the
project's endorsement recorded in this same document: all four
mechanisms shipped as root packages, the genericity checks were adopted
(crux#225), and the v0 stability bar and its CI ratchet landed (crux#251).
Outside the roadmap, the work services (RFC #114) shipped as CLI commands
and serve routes, and six tagged releases have gone out since the split
(v0.2.0 on 2026-10-29 through v0.7.0 on 2026-12-31 — the first cut under
the restored procedure, its changelog section recorded ahead of its tag
per the release procedure's ordering).
A gate whose trigger condition — an unrecorded soak — has no
definition of done anyone can check binds nothing real.

New public contract is now gated by what replaced the soak: the admission
test above ("Admission test for future extractions") for anything that
would add mechanism surface, and the v1.0 stability bar ("The stability
bar") for what the mechanism packages may promise. An adapter that pulls
an ecosystem SDK into the core, or any other widening beyond that, meets
those two gates or does not ship.

The order the section suggested for after the soak is now part of the
historical record — all four mechanisms have shipped, as the "Shipped as"
column of the table above names, so the list below records the proposal's
reasoning rather than a queue:

1. Effect ledger. It has the clearest failure mode to test and the smallest
   contract to stabilize.
2. Audit chain. It depends on nothing else and can be verified offline from
   day one.
3. Gate pipeline. It composes the other mechanisms without owning policy.
4. Sandbox profiles. It has the largest adapter surface and benefits from
   the versioning and vocabulary checks already being green.

Each step was additive and reversible; the admission test's strictest row,
a second consumer, is the one still outstanding, and the v1.0 bar above
tracks it.

## Credit and the reference implementation

Hive is the reference implementation for all four mechanisms. The effect
ledger follows the journaling and reconciliation boundary in
`src/pkg/convergence/mutation`. The audit chain follows
`src/pkg/auditchain`, including its canonical JSON hashing and offline
verifier. The sandbox profiles follow `src/crux/sandbox` and
`src/crux/kubejob`. The gate pipeline follows `src/crux/toolapprove`, the
seam Hive already puts in front of tool calls.

Hive remains the full control-plane example: it wires these mechanisms into
a complete system with agents, repositories, review, merge and fleet
operation. Crux ships the mechanisms. Hive shows one complete way to use
them, and it is the proof that the mechanisms are sufficient.
