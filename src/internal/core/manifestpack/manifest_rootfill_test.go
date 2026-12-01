package manifestpack

import (
	"strings"
	"testing"
)

func TestManifestRootFillRoundTrips(t *testing.T) {
	m, err := saveAndLoad(t, map[string]SetSource{
		"fontawesome": {Package: "@fortawesome/fontawesome-free", Path: "svgs", RootFill: "currentColor", RootFillPosition: "first"},
		"zondicons":   {Package: "zondicons", Path: "x", Slugify: true},
		"ikonate":     {Package: "ikonate", Path: "icons", RootFill: "none", RootStroke: "currentColor"},
		"uiw-icons":   {Package: "uiw", Path: "icon", Recolor: []string{"#555", "#4A4A4A"}},
		"teeny-icons": {Package: "teenyicons", Variants: []Variant{
			{Path: "solid", RootFill: "currentColor"},
			{Path: "outline", Suffix: "-o"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fa := m.Sets["fontawesome"]; fa.RootFill != "currentColor" || fa.RootFillPosition != "first" {
		t.Errorf("fontawesome = %+v", fa)
	}
	if ik := m.Sets["ikonate"]; ik.RootFill != "none" || ik.RootStroke != "currentColor" {
		t.Errorf("ikonate = %+v", ik)
	}
	if c := m.Sets["uiw-icons"].Recolor; len(c) != 2 || c[1] != "#4A4A4A" {
		t.Errorf("recolor = %v", c)
	}
	if !m.Sets["zondicons"].Slugify {
		t.Error("slugify lost")
	}
	if m.Sets["teeny-icons"].Variants[0].RootFill != "currentColor" {
		t.Error("variant root_fill lost")
	}
}

func TestManifestRefusesBadRootFill(t *testing.T) {
	tests := []struct {
		name string
		src  SetSource
		want string
	}{
		{"other colour", SetSource{Package: "p", Path: "x", RootFill: "red"}, "only \"currentColor\" or \"none\""},
		{"root_stroke other than currentColor", SetSource{Package: "p", Path: "x", RootStroke: "red"}, "root_stroke"},
		{"recolor none", SetSource{Package: "p", Path: "x", Recolor: []string{"none"}}, "recolor"},
		{"recolor not a colour", SetSource{Package: "p", Path: "x", Recolor: []string{"#55\"/><script"}}, "recolor"},
		{"bad position", SetSource{Package: "p", Path: "x", RootFill: "currentColor", RootFillPosition: "middle"}, "want \"first\" or \"last\""},
		{"position without fill", SetSource{Package: "p", Path: "x", RootFillPosition: "first"}, "without a root_fill"},
		{"set and variant", SetSource{Package: "p", RootFill: "currentColor", Variants: []Variant{{Path: "a", RootFill: "currentColor"}}}, "use one"},
		{"bad variant", SetSource{Package: "p", Variants: []Variant{{Path: "a", RootFill: "blue"}}}, "variant 0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := saveAndLoad(t, map[string]SetSource{"s": tc.src})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}
