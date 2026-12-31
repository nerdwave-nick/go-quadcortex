package quadcortex_test

import (
	"errors"
	"testing"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
)

func TestScene(t *testing.T) {
	for s := quadcortex.SceneA; s <= quadcortex.SceneH; s++ {
		for _, text := range []string{s.String(), string(rune('a' + s))} {
			got, err := quadcortex.ParseScene(text)
			if err != nil || got != s {
				t.Errorf("ParseScene(%q) = %v, %v; want %v", text, got, err, s)
			}
		}
	}
	if quadcortex.SceneC.String() != "C" {
		t.Errorf("SceneC = %q", quadcortex.SceneC)
	}
	for _, bad := range []string{"", "I", "1", "AB", "@"} {
		if _, err := quadcortex.ParseScene(bad); !errors.Is(err, quadcortex.ErrInvalid) {
			t.Errorf("ParseScene(%q): err = %v, want ErrInvalid", bad, err)
		}
	}
	if quadcortex.Scene(8).Valid() || quadcortex.Scene(8).String() != "Scene(8)" {
		t.Errorf("Scene(8) valid or misprinted")
	}
}

func TestRowColumnCell(t *testing.T) {
	for i, name := range []string{"1A", "1B", "2A", "2B"} {
		r, err := quadcortex.ParseRow(name)
		if err != nil || int(r) != i || r.String() != name {
			t.Errorf("ParseRow(%q) = %v, %v", name, r, err)
		}
	}
	if r, err := quadcortex.ParseRow("2b"); err != nil || r != quadcortex.Row2B {
		t.Errorf("ParseRow(2b) = %v, %v", r, err)
	}
	for _, bad := range []string{"", "3A", "1C", "2"} {
		if _, err := quadcortex.ParseRow(bad); !errors.Is(err, quadcortex.ErrInvalid) {
			t.Errorf("ParseRow(%q): %v", bad, err)
		}
	}
	for _, bad := range []string{"0", "9", "x", ""} {
		if _, err := quadcortex.ParseColumn(bad); !errors.Is(err, quadcortex.ErrInvalid) {
			t.Errorf("ParseColumn(%q): %v", bad, err)
		}
	}
	c, err := quadcortex.ParseCell("2B/8")
	if err != nil || c != (quadcortex.Cell{Row: quadcortex.Row2B, Column: 7}) || c.String() != "2B/8" {
		t.Errorf("ParseCell(2B/8) = %v, %v", c, err)
	}
	for _, bad := range []string{"2B", "2B/0", "5A/1", "/", "2B/8/1"} {
		if _, err := quadcortex.ParseCell(bad); !errors.Is(err, quadcortex.ErrInvalid) {
			t.Errorf("ParseCell(%q): %v", bad, err)
		}
	}
	if (quadcortex.Cell{Row: 4}).Valid() || (quadcortex.Cell{Column: 8}).Valid() {
		t.Errorf("off-grid cell reported valid")
	}
}

func TestPresetRef(t *testing.T) {
	p := quadcortex.PresetRef{Setlist: "/media/p4/Presets/X", Position: 3}
	if !p.Valid() || p.String() != `"/media/p4/Presets/X" #3` {
		t.Errorf("%v valid=%v", p, p.Valid())
	}
	for _, bad := range []quadcortex.PresetRef{{}, {Setlist: "x", Position: -1}} {
		if bad.Valid() {
			t.Errorf("%v reported valid", bad)
		}
	}
	if s := (quadcortex.PresetRef{Setlist: "f", Factory: true}).String(); s != `"f" #0 (factory)` {
		t.Errorf("factory String = %s", s)
	}
}
