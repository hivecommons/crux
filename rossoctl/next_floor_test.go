package rossoctl

import (
	"testing"

	"github.com/hivecommons/crux/config"
)

// Next-floor residue for the rossoctl package (crux#595): AllStatuses's
// per-agent config attachment and AgentCapabilities's unknown-agent arm.

func TestAllStatusesCarriesEachAgentsDefinition(t *testing.T) {
	b := newBackend(t)
	b.AddAgent("w", config.AgentConfig{Mode: "ISSUES_AND_PRS", Backend: "claude", Model: "sonnet"})
	all := b.AllStatuses()
	p, ok := all["w"]
	if !ok {
		t.Fatal("a defined agent is missing from AllStatuses")
	}
	if p.Config.Model != "sonnet" || p.Config.Mode != "ISSUES_AND_PRS" {
		t.Fatalf("AllStatuses did not attach the definition: %+v", p.Config)
	}
}

func TestAgentCapabilitiesRefusesAnUnknownAgent(t *testing.T) {
	b := newBackend(t)
	b.AddAgent("w", config.AgentConfig{Mode: "ISSUES_AND_PRS", Backend: "claude", Model: "sonnet"})
	if issue, pr, merge, ok := b.AgentCapabilities("nope"); ok || issue || pr || merge {
		t.Fatalf("AgentCapabilities(unknown) = %t %t %t %t, want all false", issue, pr, merge, ok)
	}
	// A defined agent still answers, so the refusal is about the name.
	if _, _, _, ok := b.AgentCapabilities("w"); !ok {
		t.Fatal("AgentCapabilities(w) = not ok, want ok")
	}
}
