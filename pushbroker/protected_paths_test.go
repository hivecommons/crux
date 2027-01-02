package pushbroker

import (
	"context"
	"slices"
	"testing"
)

// The built-in list names no host's repository layout, and a host that
// configured nothing keeps exactly the list crux had before (crux#751).
func TestEffectiveProtectedPaths(t *testing.T) {
	hivePaths := []string{"bin/gh-wrapper.sh", "deploy/bin/gh-wrapper.sh", "policies/", "hive.yaml.dashboard"}
	for _, p := range hivePaths {
		if slices.Contains(DefaultProtectedPaths, p) {
			t.Errorf("DefaultProtectedPaths still carries the Hive path %q", p)
		}
	}
	for name, tc := range map[string]struct {
		host *[]string
		want []string
	}{
		"unset keeps the Hive paths":                    {nil, hivePaths},
		"empty adds nothing":                            {&[]string{}, nil},
		"list replaces the Hive paths and drops blanks": {&[]string{" deploy/prod/ ", "", "  "}, []string{"deploy/prod/"}},
	} {
		t.Run(name, func(t *testing.T) {
			want := append(slices.Clone(DefaultProtectedPaths), tc.want...)
			got := EffectiveProtectedPaths(tc.host)
			if !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
			got[0] = "mutated"
			if DefaultProtectedPaths[0] == "mutated" {
				t.Fatal("the result aliases DefaultProtectedPaths")
			}
		})
	}
}

func TestBrokerAppliesTheHostProtectedPaths(t *testing.T) {
	for name, tc := range map[string]struct {
		host    *[]string
		file    string
		refused bool
	}{
		"unset refuses policies/":         {nil, "policies/a.md", true},
		"empty allows policies/":          {&[]string{}, "policies/a.md", false},
		"empty still refuses workflows":   {&[]string{}, ".github/workflows/ci.yml", true},
		"list refuses its own path":       {&[]string{"deploy/prod/"}, "deploy/prod/app.yaml", true},
		"list still refuses agent config": {&[]string{"deploy/prod/"}, ".claude/settings.json", true},
	} {
		t.Run(name, func(t *testing.T) {
			b := shadowBroker(t, shadowScriptedGit(tc.file+"\x00"), nil)
			b.ProtectedPaths = EffectiveProtectedPaths(tc.host)
			res, err := b.Run(context.Background())
			if refused := slices.Equal(res.ProtectedReject, []string{tc.file}); refused != tc.refused || res.Pushed == tc.refused {
				t.Fatalf("refused %v, pushed %v, err %v; want refused %v", res.ProtectedReject, res.Pushed, err, tc.refused)
			}
		})
	}
}
