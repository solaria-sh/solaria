package providers

import (
	"slices"
	"testing"

	"github.com/solaria-sh/solaria/internal/providers/tools"
)

// TestToolLists checks that every provider in this build has a list of its
// host's built-in tools, so validate can check an agent's (ADR 0023), and
// that no list names a provider the build lacks.
func TestToolLists(t *testing.T) {
	if got, want := tools.Providers(), Names(); !slices.Equal(got, want) {
		t.Errorf("tool lists for %v, providers %v", got, want)
	}
}
