package recipes

import (
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/manifestpack"
)

func TestRootFillsNameTheUnmarkedVariantByWhatItIsNot(t *testing.T) {
	got := rootFills(manifestpack.SetSource{Variants: []manifestpack.Variant{
		{Path: "solid", RootFill: "currentColor"},
		{Path: "outline", Suffix: "-o"},
	}})
	if len(got) != 1 || len(got[0].Except) != 1 || got[0].Except[0].Suffix != "-o" || got[0].First {
		t.Fatalf("rootFills = %+v", got)
	}

	set := rootFills(manifestpack.SetSource{Path: "svgs", RootFill: "currentColor", RootFillPosition: "first"})
	if len(set) != 1 || !set[0].First || set[0].Prefix != "" {
		t.Fatalf("set-level rootFills = %+v", set)
	}
	if n := rootFills(manifestpack.SetSource{Path: "x"}); len(n) != 0 {
		t.Fatalf("no root_fill gave %+v", n)
	}
}
