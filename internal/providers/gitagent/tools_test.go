package gitagent

import (
	"slices"
	"testing"

	"github.com/solaria-sh/solaria/internal/providers/tools"
)

// TestToolList checks that the tools validate accepts for gitagent (ADR
// 0023) are exactly the ones tools() knows: those it gates on the card,
// and those always on.
func TestToolList(t *testing.T) {
	got, _ := tools.For(Name)
	want := slices.Sorted(slices.Values(slices.Concat(gated, alwaysOn)))
	if !slices.Equal(got, want) {
		t.Errorf("tools.For(%s) = %v, want %v", Name, got, want)
	}
}
