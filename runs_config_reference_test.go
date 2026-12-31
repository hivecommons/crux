// Runs-config reference-drift check (crux#689): the runs-config table in
// docs/work-services-integration-guide.md says it is the whole schema of
// `crux serve --runs-config`, and the load path is strict
// (DisallowUnknownFields), so the table is an operator's only discovery
// path. Six operator-facing keys shipped absent from it. This is the
// comparison, one-directional like the README checks (code to doc): every
// JSON key of runs.Config must be a row there, except the `job` block,
// which the guide delegates to the agent sandbox's `sandbox.job` nested
// key index (agent_definitions_reference_test.go guards that block's own
// keys).

package crux_test

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/runs"
)

const runsConfigGuide = "docs/work-services-integration-guide.md"

// TestRunsConfigDocumentsEveryKey requires each JSON key of runs.Config to
// appear as a code span of its own in the guide, and the guide to keep its
// delegation sentence for the `job` block, so pruning that subtree from the
// walk cannot hide an undocumented block.
func TestRunsConfigDocumentsEveryKey(t *testing.T) {
	b, err := os.ReadFile(runsConfigGuide)
	if err != nil {
		t.Fatalf("reading %s: %v", runsConfigGuide, err)
	}
	body := stripFencedBlocks(string(b))

	codeSpan := regexp.MustCompile("`([^`\n]+)`")
	var spans []string
	for _, m := range codeSpan.FindAllStringSubmatch(body, -1) {
		spans = append(spans, m[1])
	}

	if !strings.Contains(body, "same block as the agent sandbox's `sandbox.job`") {
		t.Errorf("%s no longer delegates the `job` block to the agent sandbox's `sandbox.job` nested key index; either restore the delegation or document the block's keys here and drop the pruning in this test", runsConfigGuide)
	}

	var missing []string
	for _, path := range jsonKeyPaths(reflect.TypeOf(runs.Config{}), "", map[reflect.Type]bool{}) {
		if path == "job" || strings.HasPrefix(path, "job.") {
			continue // delegated to docs/agent-definitions.md, see above
		}
		if !slices.Contains(spans, path) {
			missing = append(missing, path)
		}
	}
	if len(missing) > 0 {
		t.Errorf("runs.Config JSON keys not documented in %s: %s", runsConfigGuide, strings.Join(missing, ", "))
	}
}

// TestRunsConfigDocumentsPackageDefaults keeps the default values the
// guide states tied to the constants runs.Defaults fills from, so a change
// there fails here until the guide follows.
func TestRunsConfigDocumentsPackageDefaults(t *testing.T) {
	b, err := os.ReadFile(runsConfigGuide)
	if err != nil {
		t.Fatalf("reading %s: %v", runsConfigGuide, err)
	}
	body := stripFencedBlocks(string(b))

	for _, want := range []string{
		fmt.Sprint(runs.DefaultTimeout.Milliseconds()),
		fmt.Sprint(runs.DefaultMaxTimeout.Milliseconds()),
		fmt.Sprint(runs.DefaultMaxOutputBytes),
		fmt.Sprint(runs.DefaultMaxOutputCap),
		humanDuration(runs.DefaultTimeout),
		humanDuration(runs.DefaultMaxTimeout),
		humanBytes(runs.DefaultMaxOutputBytes),
		humanBytes(runs.DefaultMaxOutputCap),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s does not state the runs package default %q; keep the runs-config table's defaults in step with runs.DefaultTimeout and friends", runsConfigGuide, want)
		}
	}
}

// humanDuration renders a whole-minute-or-hour duration the way the guide
// does ("10 minutes", "2 hours").
func humanDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour")
	case d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute")
	}
	return d.String()
}

// humanBytes renders a whole-multiple-of-a-MiB size the way the guide does
// ("1 MiB", "64 MiB").
func humanBytes(n int64) string {
	return fmt.Sprintf("%d MiB", n>>20)
}

// plural renders "1 unit" / "n units".
func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// jsonKeyPaths returns the dotted JSON path of every key that decodes into
// the struct type rt, descending through pointers, slices and map values.
// open holds the struct types on the current path, to stop at a recursive
// type. It is yamlKeyPaths from agent_definitions_reference_test.go over
// json tags instead.
func jsonKeyPaths(rt reflect.Type, prefix string, open map[reflect.Type]bool) []string {
	for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array || rt.Kind() == reflect.Map {
		rt = rt.Elem()
	}
	if rt.Kind() != reflect.Struct || open[rt] {
		return nil
	}
	open[rt] = true
	defer delete(open, rt)

	var paths []string
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		paths = append(paths, prefix+name)
		paths = append(paths, jsonKeyPaths(f.Type, prefix+name+".", open)...)
	}
	return paths
}
