package tools

import (
	"slices"
	"testing"
)

func TestFor(t *testing.T) {
	for _, p := range Providers() {
		got, ok := For(p)
		if !ok || len(got) == 0 || !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
			t.Errorf("%s: %v, %v: want a sorted list without duplicates", p, got, ok)
		}
	}
	if _, ok := For("nope"); ok {
		t.Error("For(nope) found a list")
	}
}
