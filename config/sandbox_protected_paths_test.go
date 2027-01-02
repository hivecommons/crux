package config

import (
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

// Unset and empty mean different lists to the push broker, so both must
// survive the YAML file and the JSON policy snapshot a sidecar decodes.
func TestSandboxProtectedPathsRoundTrip(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml string
		want *[]string
	}{
		"unset": {"enabled: true\n", nil},
		"null":  {"protected_paths:\n", nil},
		"empty": {"protected_paths: []\n", &[]string{}},
		"list":  {"protected_paths: [policies/, hive.yaml.dashboard]\n", &[]string{"policies/", "hive.yaml.dashboard"}},
	} {
		t.Run(name, func(t *testing.T) {
			var in, viaYAML, viaJSON AgentSandboxConfig
			if err := yaml.Unmarshal([]byte(tc.yaml), &in); err != nil {
				t.Fatal(err)
			}
			y, err := yaml.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			if err := yaml.Unmarshal(y, &viaYAML); err != nil {
				t.Fatal(err)
			}
			j, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(j, &viaJSON); err != nil {
				t.Fatal(err)
			}
			for via, got := range map[string]*[]string{"file": in.ProtectedPaths, "yaml": viaYAML.ProtectedPaths, "json": viaJSON.ProtectedPaths} {
				if !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s: got %v, want %v", via, got, tc.want)
				}
			}
		})
	}
}
