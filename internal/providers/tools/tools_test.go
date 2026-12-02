package tools

import (
	"slices"
	"testing"
)

func TestFor(t *testing.T) {
	for _, p := range Providers() {
		got, ok := For(p)
		// OpenBot's list is empty: its agents get their own provider's
		// tools, which Solaria doesn't set.
		empty := len(got) == 0 && p != "openbot"
		if !ok || empty || !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
			t.Errorf("%s: %v, %v: want a sorted list without duplicates", p, got, ok)
		}
	}
	if _, ok := For("nope"); ok {
		t.Error("For(nope) found a list")
	}
}
