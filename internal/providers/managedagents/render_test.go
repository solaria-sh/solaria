package managedagents

import (
	"encoding/json"
	"testing"

	"github.com/solaria-sh/solaria/internal/providers/tools"
)

// TestToolConfigCoversTheToolset checks that every tool validate accepts
// for managed-agents (ADR 0023) becomes that tool's own config, with the
// policy asked for, rather than falling through to another tool's.
func TestToolConfigCoversTheToolset(t *testing.T) {
	names, ok := tools.For(Name)
	if !ok {
		t.Fatal("no tool list for managed-agents")
	}
	for _, name := range names {
		for _, ask := range []bool{false, true} {
			b, err := json.Marshal(toolConfig(name, ask))
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Name   string `json:"name"`
				Policy struct {
					Type string `json:"type"`
				} `json:"permission_policy"`
			}
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			want := "always_allow"
			if ask {
				want = "always_ask"
			}
			if got.Name != name || got.Policy.Type != want {
				t.Errorf("toolConfig(%s, %v) = %s", name, ask, b)
			}
		}
	}
}
