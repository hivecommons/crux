package api_test

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/trajectory"
)

// mirrors pairs every api type commented "mirrors crux.X" in runtime.go with
// the crux type it copies. A field added to the crux type but not the mirror
// is silently dropped on the sidecar wire (crux.KickOutcome.Tail was, #20877),
// so every mirror must carry every field of its original.
var mirrors = map[string][2]any{
	"PauseCausation":       {crux.PauseCausation{}, api.PauseCausation{}},
	"KickDispatch":         {crux.KickDispatch{}, api.KickDispatch{}},
	"KickLogInfo":          {crux.KickLogInfo{}, api.KickLogInfo{}},
	"ResumeHandle":         {crux.ResumeHandle{}, api.ResumeHandle{}},
	"StartFailureSnapshot": {crux.StartFailureSnapshot{}, api.StartFailureSnapshot{}},
	"RestartEvent":         {crux.RestartEvent{}, api.RestartEvent{}},
	"KickRecord":           {crux.KickRecord{}, api.KickRecord{}},
	"Condition":            {crux.Condition{}, api.Condition{}},
	"KickOutcome":          {crux.KickOutcome{}, api.KickOutcome{}},
	"PauseTransition":      {crux.PauseTransitionEvent{}, api.PauseTransition{}},
}

func TestMirrorsCarryEveryCruxField(t *testing.T) {
	for name, p := range mirrors {
		checkMirrorFields(t, name, p[0], p[1])
	}
}

// TestTrajectoryAgentCarriesEveryAgentViewField keeps api.TrajectoryAgent, the
// wire copy of trajectory.AgentView serve builds field by field, from
// dropping a field the trajectory lane adds (crux#692).
func TestTrajectoryAgentCarriesEveryAgentViewField(t *testing.T) {
	checkMirrorFields(t, "TrajectoryAgent", trajectory.AgentView{}, api.TrajectoryAgent{})
}

// checkMirrorFields fails for every exported field of orig the api mirror
// named name does not carry.
func checkMirrorFields(t *testing.T, name string, origV, mirrorV any) {
	t.Helper()
	orig, mirror := reflect.TypeOf(origV), reflect.TypeOf(mirrorV)
	have := map[string]bool{}
	for i := 0; i < mirror.NumField(); i++ {
		have[mirror.Field(i).Name] = true
	}
	for i := 0; i < orig.NumField(); i++ {
		f := orig.Field(i)
		if f.IsExported() && !have[f.Name] {
			t.Errorf("api.%s lacks field %s of %s: it is dropped on the sidecar wire", name, f.Name, orig)
		}
	}
}

// TestEveryMirrorCommentIsCovered fails when runtime.go gains a "mirrors
// crux.X" type that the table above does not check.
func TestEveryMirrorCommentIsCovered(t *testing.T) {
	src, err := os.ReadFile("runtime.go")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, m := range regexp.MustCompile(`(?m)^// (\w+) mirrors crux\.\w+\.`).FindAllStringSubmatch(string(src), -1) {
		found = append(found, m[1])
	}
	sort.Strings(found)
	for _, n := range found {
		if _, ok := mirrors[n]; !ok {
			t.Errorf("api.%s is commented as a crux mirror but is not in the parity table", n)
		}
	}
	if len(found) != len(mirrors) {
		t.Errorf("runtime.go has %d mirror comments, table has %d", len(found), len(mirrors))
	}
}
