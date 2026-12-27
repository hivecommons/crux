// Agent definition reference-drift check (crux#415): docs/agent-definitions.md
// says it documents every YAML key of config.AgentConfig and its nested types.
// Nothing compared the two, so tools.allow shipped undocumented. This is the
// comparison, one-directional like the README checks (code to doc).

package crux_test

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
)

const agentDefinitionsDoc = "docs/agent-definitions.md"

// TestAgentDefinitionsDocumentsEveryYAMLKey requires each top-level key to
// appear as a code span of its own, and each nested key to be listed in the
// "Nested key index" row of the block that holds it. Matching nested keys per
// block matters: names such as allow, enabled and type recur across blocks and
// as prose values, so a mention anywhere in the page would not show that
// tools.allow is documented.
func TestAgentDefinitionsDocumentsEveryYAMLKey(t *testing.T) {
	b, err := os.ReadFile(agentDefinitionsDoc)
	if err != nil {
		t.Fatalf("reading %s: %v", agentDefinitionsDoc, err)
	}
	body := stripFencedBlocks(string(b))

	codeSpan := regexp.MustCompile("`([^`\n]+)`")
	spans := func(s string) []string {
		var out []string
		for _, m := range codeSpan.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return out
	}

	before, index, found := strings.Cut(body, "\n### Nested key index\n")
	if !found {
		t.Fatalf("%s has no \"Nested key index\" section", agentDefinitionsDoc)
	}
	index, after, _ := strings.Cut(index, "\n#")
	nested := map[string][]string{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([^`]+)` \\| ([^|]*) \\|").FindAllStringSubmatch(index, -1) {
		nested[m[1]] = spans(m[2])
	}

	// The index holds nested keys only, so it cannot vouch for a top-level one.
	topLevel := spans(before + "\n" + after)
	var missing []string
	for _, path := range yamlKeyPaths(reflect.TypeOf(config.AgentConfig{}), "", map[reflect.Type]bool{}) {
		documented := slices.Contains(topLevel, path)
		if i := strings.LastIndex(path, "."); i >= 0 {
			documented = slices.Contains(nested[path[:i]], path[i+1:])
		}
		if !documented {
			missing = append(missing, path)
		}
	}
	if len(missing) > 0 {
		t.Errorf("config.AgentConfig YAML keys not documented in %s (nested keys belong in the \"Nested key index\"): %s",
			agentDefinitionsDoc, strings.Join(missing, ", "))
	}
}

// yamlKeyPaths returns the dotted YAML path of every key that decodes into the
// struct type rt, descending through pointers, slices and map values. open
// holds the struct types on the current path, to stop at a recursive type.
func yamlKeyPaths(rt reflect.Type, prefix string, open map[reflect.Type]bool) []string {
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
		name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if slices.Contains(strings.Split(opts, ","), "inline") {
			paths = append(paths, yamlKeyPaths(f.Type, prefix, open)...)
			continue
		}
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		paths = append(paths, prefix+name)
		paths = append(paths, yamlKeyPaths(f.Type, prefix+name+".", open)...)
	}
	return paths
}
