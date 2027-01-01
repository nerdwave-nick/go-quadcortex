package quadcortex_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fakeqc"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
)

// parseModels parses a catalogue with the given <Model> elements.
func parseModels(t *testing.T, models string) *quadcortex.Catalogue {
	t.Helper()
	c, err := quadcortex.ParseCatalogue(fakeqc.PackCatalogue(
		`<Models><Category id="1" name="c">` + models + `</Category></Models>`))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// parseParam parses a model with one parameter with the given attributes.
func parseParam(t *testing.T, attrs string) quadcortex.ParamInfo {
	t.Helper()
	m, ok := parseModels(t, `<Model id="1" name="m"><Parameter name="P" `+attrs+`/></Model>`).Model(1)
	if !ok || len(m.Params) != 1 {
		t.Fatalf("Model = %+v, %v", m, ok)
	}
	return m.Params[0]
}

func TestParseCatalogue(t *testing.T) {
	c, err := quadcortex.ParseCatalogue(fakeqc.PackCatalogue(fakeqc.Catalogue))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := c.Model(7000)
	if !ok || m.ID != 7000 || m.Name != "Test Gate" || m.BasedOn != "" || len(m.Params) != 4 {
		t.Fatalf("Model(7000) = %+v, %v", m, ok)
	}
	for i, p := range m.Params {
		if p.Index != i {
			t.Errorf("parameter %d has index %d", i, p.Index)
		}
	}
	if p := m.Params[0]; p.Name != "THRESHOLD" || p.Type != "float" || p.Unit != "dB" || p.Min != -90 || p.Max != 0 ||
		p.Default != -60 || !p.HasDefault || p.Labels != nil || p.Interpolated() {
		t.Errorf("THRESHOLD = %+v", p)
	}
	if p := m.Params[3]; p.Min != 0 || p.Max != 1000 || p.Default != 50 || !p.HasDefault || !p.Interpolated() {
		t.Errorf("HOLD = %+v", p)
	}
	if m, _ := c.Model(4000); m.BasedOn != "Imaginary Amp 100" || len(m.Params) != 4 || m.Params[1].Unit != "dB" {
		t.Errorf("Model(4000) = %+v", m)
	}
	if m, ok := c.Model(1); ok {
		t.Errorf("Model(1) = %+v", m)
	}
	if m, ok := new(quadcortex.Catalogue).Model(1); ok {
		t.Errorf("zero Catalogue: Model(1) = %+v", m)
	}

	// What Model returns is the caller's own.
	m.Params[1].Labels[0] = "changed"
	m.Params[0].Name = "changed"
	if m, _ := c.Model(7000); m.Params[0].Name != "THRESHOLD" || m.Params[1].Labels[0] != "Soft" {
		t.Errorf("the catalogue changed: %+v", m)
	}
}

func TestParseCatalogueAttributes(t *testing.T) {
	p := parseParam(t, `type=" fader " units=" ms " steps="11" min_string="OFF" mid_string=" C " max_string="INF"
		showAsInteger="true" hidden="true" min=" 1 " max=" 3 " skew=" 2 " defaultValue=" 2 " unknown="x"`)
	if p.Name != "P" || p.Type != "fader" || p.Unit != "ms" || p.Steps != 11 || p.MinLabel != "OFF" || p.MidLabel != "C" ||
		p.MaxLabel != "INF" || !p.Integer || !p.Hidden || p.Min != 1 || p.Max != 3 || p.Default != 2 || !p.Scaled() || !p.Settable() {
		t.Errorf("param = %+v", p)
	}
	p = parseParam(t, `type="float" showAsInteger="false" hidden=""`)
	if p.Integer || p.Hidden || p.HasDefault || p.Scaled() || !p.Settable() || p.Steps != 0 {
		t.Errorf("param = %+v", p)
	}
	// A default is known even where the scale isn't.
	p = parseParam(t, `type="float" min="MIN_INPUT_TRIM" max="MAX_INPUT_TRIM" defaultValue="-3"`)
	if p.Scaled() || p.Default != -3 || !p.HasDefault || p.Min != 0 || p.Max != 0 {
		t.Errorf("param = %+v", p)
	}
}

func TestParseCatalogueModels(t *testing.T) {
	c := parseModels(t, `
		<Model id=" 5 " name="first"><Parameter name="LEVEL" type="float"/><Padding><Parameter name="no" type="float"/></Padding>
			<Parameter name="LEVEL" type="float"/></Model>
		<Model id="5" name="second"/>
		<Model id="x" name="bad"/><Model name="none"/><Model id="0"/><Model id="-1"/><Model id="4294967296"/>
		<Other><Model id="6"/></Other>`)
	m, ok := c.Model(5)
	if !ok || m.Name != "first" || len(m.Params) != 2 || m.Params[0].Name != m.Params[1].Name || m.Params[1].Index != 1 {
		t.Errorf("Model(5) = %+v, %v", m, ok)
	}
	for _, id := range []quadcortex.ModelID{0, 6} {
		if m, ok := c.Model(id); ok {
			t.Errorf("Model(%d) = %+v", id, m)
		}
	}
}

func TestCatalogueClones(t *testing.T) {
	const base = `<Model id="10" name="Base" tm="Thing">
		<Parameter name="A" type="float" min="0" max="1"/>
		<Parameter name="B" type="comboBox" steps="2" stepNames="x,y"/>
		<Parameter name="C" type="grMeter"/></Model>`
	tests := []struct {
		name, models string
		want         string // names of model 11's parameters
	}{
		{"same", base + `<Model id="11" clones="10"/>`, "A B C"},
		{"replace", base + `<Model id="11" clones=" 10 "><Parameter name="B2" type="float" replaces=" 1 "/></Model>`, "A B2 C"},
		{"append", base + `<Model id="11" clones="10"><Parameter name="D" type="float"/><Parameter name="E" type="float"/></Model>`, "A B C D E"},
		{"both", base + `<Model id="11" clones="10"><Parameter name="D" type="float"/>
			<Parameter name="C2" type="float" replaces="2"/><Parameter name="E" type="float"/><Parameter name="A2" type="float" replaces="0"/></Model>`, "A2 B C2 D E"},
		{"base after clone", `<Model id="11" clones="10"><Parameter name="A2" type="float" replaces="0"/></Model>` + base, "A2 B C"},
		{"missing base", `<Model id="11" clones="12"><Parameter name="D" type="float"/></Model>`, ""},
		{"unusable base", base + `<Model id="11" clones="Base"><Parameter name="D" type="float"/></Model>`, ""},
		{"empty base", base + `<Model id="11" clones=""><Parameter name="D" type="float"/></Model>`, ""},
		{"clone of a clone", base + `<Model id="12" clones="10"/><Model id="11" clones="12"/>`, ""},
		{"clone of itself", `<Model id="11" clones="11"><Parameter name="D" type="float"/></Model>`, ""},
		{"index outside the base", base + `<Model id="11" clones="10"><Parameter name="D" type="float" replaces="3"/></Model>`, ""},
		{"index of an appended one", base + `<Model id="11" clones="10"><Parameter name="D" type="float"/><Parameter name="D2" type="float" replaces="3"/></Model>`, ""},
		{"negative index", base + `<Model id="11" clones="10"><Parameter name="D" type="float" replaces="-1"/></Model>`, ""},
		{"index that is a name", base + `<Model id="11" clones="10"><Parameter name="D" type="float" replaces="A"/></Model>`, ""},
		{"empty index", base + `<Model id="11" clones="10"><Parameter name="D" type="float" replaces=""/></Model>`, ""},
		{"replaces without clones", base + `<Model id="11" replaces="Base"><Parameter name="D" type="float" replaces="1"/><Parameter name="E" type="float" replaces="x"/></Model>`, "D E"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := parseModels(t, tt.models)
			m, ok := c.Model(11)
			if !ok || m.ID != 11 {
				t.Fatalf("Model(11) = %+v, %v", m, ok)
			}
			var names []string
			for i, p := range m.Params {
				names = append(names, p.Name)
				if p.Index != i {
					t.Errorf("%s has index %d, want %d", p.Name, p.Index, i)
				}
			}
			if got := strings.Join(names, " "); got != tt.want {
				t.Errorf("parameters %q, want %q", got, tt.want)
			}
			// The base is as it was.
			for i := range m.Params {
				for j := range m.Params[i].Labels {
					m.Params[i].Labels[j] = "changed"
				}
			}
			if b, ok := c.Model(10); ok && (len(b.Params) != 3 || b.Params[0].Name != "A" || b.Params[1].Labels[0] != "x") {
				t.Errorf("base = %+v", b)
			}
		})
	}

	// A replacement takes the whole parameter's place.
	m, _ := parseModels(t, base+`<Model id="11" name="Clone" tm="Other" clones="10">
		<Parameter name="B2" type="float" min="-90" max="0" skew="0.6" replaces="1"/></Model>`).Model(11)
	if m.Name != "Clone" || m.BasedOn != "Other" {
		t.Errorf("model = %+v", m)
	}
	if p := m.Params[1]; p.Labels != nil || p.Steps != 0 || p.Min != -90 || !p.Scaled() {
		t.Errorf("replacement = %+v", p)
	}
}

func TestParamScale(t *testing.T) {
	tests := []struct {
		attrs      string
		real, wire float64
	}{
		{`min="-90" max="0" skew="0.6"`, -63, 0.4856},    // protocol.md 7.8 [E8]
		{`min="-90" max="0" skew=" 0.6 "`, -63, 0.4856},  // spaces
		{`min="0" max="10"`, 2.5, 0.25},                  // no skew
		{`min="0" max="10" skew=""`, 2.5, 0.25},          // empty
		{`min="0" max="10" skew="LIN_SKEW"`, 2.5, 0.25},  // named
		{`min="0" max="10" skew=" LIN_SKEW "`, 2.5, .25}, // named, spaces
		{`min="20" max="10000" skew="LOG_SKEW"`, 1010.1, 0.5},
		{`min="20" max="10000" skew=" LOG_SKEW "`, 1010.1, 0.5},
		{`min="0" max="10" skew="2"`, 5, 0.25},
		{`min="-1e1" max="1e1"`, 0, 0.5},
		{`min="MIN_EQ_DB" max="MAX_EQ_DB"`, 0, 0.5},
		{`min=" MIN_EQ_DB " max=" MAX_EQ_DB "`, 6, 0.75},
		{`min="MIN_MIXER_DB" max="MAX_MIXER_DB"`, 0, 0.7692308},
		{`min="MIN_CABSIM_DB" max="MAX_CABSIM_DB" skew="4.9594844"`, 0, 0.4999999},
		{`min="MIN_FXLOOP_OUT_GAIN_DB" max="MAX_FXLOOP_OUT_GAIN_DB"`, -10, 0.75},
		{`min="MIN_FXLOOP_IN_GAIN_DB" max="MAX_FXLOOP_IN_GAIN_DB"`, -1, 0.75},
		{`min="MIN_TEMPO" max="MAX_TEMPO"`, 120, 0.4},
		{`min="MIN_EQ_FREQ" max="MAX_EQ_FREQ" skew="0.17722914651016206"`, 420, 0.5},
		{`xValues="0,0.5,1" yValues="0,100,1000"`, 50, 0.25},
		{`xValues="0,0.5,1" yValues="0,100,1000"`, 100, 0.5},
		{`xValues="0, 0.5, 1" yValues=" 0 100 1000 "`, 550, 0.75},
		{`xValues="0,1" yValues="-3,3" min="0" max="1" skew="9"`, 0, 0.5},
	}
	for _, tt := range tests {
		t.Run(tt.attrs, func(t *testing.T) {
			p := parseParam(t, `type="float" `+tt.attrs)
			if !p.Scaled() || p.Interpolated() != strings.Contains(tt.attrs, "xValues") {
				t.Fatalf("Scaled %v, Interpolated %v", p.Scaled(), p.Interpolated())
			}
			v, err := p.Encode(tt.real)
			if err != nil || math.Abs(v-tt.wire) > 5e-5 || v != float64(float32(v)) {
				t.Errorf("Encode(%v) = %v, %v; want %v", tt.real, v, err, tt.wire)
			}
			if real, ok := p.Decode(v); !ok || math.Abs(real-tt.real) > 1e-3 {
				t.Errorf("Decode(%v) = %v, %v; want %v", v, real, ok, tt.real)
			}
			checkEnds(t, p)
			for _, x := range []float64{p.Min - 1e-9, p.Max + 0.001, math.NaN(), math.Inf(1), math.Inf(-1)} {
				if v, err := p.Encode(x); !errors.Is(err, quadcortex.ErrInvalid) {
					t.Errorf("Encode(%v) = %v, %v", x, v, err)
				}
			}
			for _, v := range []float64{-1e-9, 1.0001, math.NaN(), math.Inf(1), math.Inf(-1)} {
				if real, ok := p.Decode(v); ok {
					t.Errorf("Decode(%v) = %v", v, real)
				}
			}
		})
	}
}

// The stored default of a cabinet's level is 0 dB (protocol.md 7.8).
func TestParamCabinetLevel(t *testing.T) {
	p := parseParam(t, `type="float" min="MIN_CABSIM_DB" max="MAX_CABSIM_DB" skew="4.9594844" defaultValue="0" units="dB"`)
	if p.Min != -40 || p.Max != 6 {
		t.Errorf("range %v to %v", p.Min, p.Max)
	}
	if db, ok := p.Decode(0.4999999); !ok || math.Abs(db) > 0.001 {
		t.Errorf("Decode(0.4999999) = %v, %v", db, ok)
	}
}

// The unit shows 1010 Hz for this one (protocol.md 7.8 [E12]).
func TestParamLogSkew(t *testing.T) {
	p := parseParam(t, `type="float" min="20" max="10000" skew="LOG_SKEW" units="Hz"`)
	if hz, ok := p.Decode(0.5); !ok || math.Abs(hz-1010.1) > 0.1 {
		t.Errorf("Decode(0.5) = %v, %v", hz, ok)
	}
}

// checkEnds checks that the ends of a scale map exactly.
func checkEnds(t *testing.T, p quadcortex.ParamInfo) {
	t.Helper()
	for _, e := range [][2]float64{{p.Min, 0}, {p.Max, 1}} {
		if v, err := p.Encode(e[0]); err != nil || v != e[1] {
			t.Errorf("Encode(%v) = %v, %v; want %v", e[0], v, err, e[1])
		}
		if real, ok := p.Decode(e[1]); !ok || real != e[0] {
			t.Errorf("Decode(%v) = %v, %v; want %v", e[1], real, ok, e[0])
		}
	}
}

// Encode then Decode gives back the value, within what a float32 on the wire
// can carry.
func TestParamScaleRoundTrip(t *testing.T) {
	for _, attrs := range []string{
		`min="-90" max="0" skew="0.6"`,
		`min="0.1" max="0.7"`,
		`min="0.1" max="0.7" skew="0.3"`,
		`min="0.1" max="1.1" skew="3.3"`,
		`min="MIN_EQ_FREQ" max="MAX_EQ_FREQ" skew="0.17722914651016206"`,
		`min="-1e9" max="1e9" skew="0.5"`,
		`xValues="0,0.1,0.7,1" yValues="0.1,0.3,50,1000.1"`,
	} {
		t.Run(attrs, func(t *testing.T) {
			p := parseParam(t, `type="float" `+attrs)
			checkEnds(t, p)
			// A relative error e in v is one of e/skew in the distance to
			// Min; a segment of a curve is at most 4 times as steep as the
			// whole. The smallest skew here is 0.177.
			tolerance := (p.Max - p.Min) * 0x1p-24 * 7
			const n = 1000
			for i := range n + 1 {
				x := min(p.Min+(p.Max-p.Min)*float64(i)/n, p.Max)
				v, err := p.Encode(x)
				if err != nil {
					t.Fatal(err)
				}
				got, ok := p.Decode(float64(float32(v)))
				if !ok || math.Abs(got-x) > tolerance {
					t.Errorf("%v: wire %v, back %v (%v)", x, v, got, ok)
				}
				// And from the wire's side, Encode accepts what Decode gives.
				if _, err := p.Encode(got); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func TestParamWithoutScale(t *testing.T) {
	for _, attrs := range []string{
		``, `min="0"`, `max="1"`, `min="" max=""`,
		`min="1" max="0"`, `min="1" max="1"`,
		`min="NaN" max="1"`, `min="0" max="Inf"`, `min="-inf" max="0"`, `min="0" max="1e999"`,
		`min="-1.7e308" max="1.7e308"`,
		`min="0" max="1x"`, `min="0" max="1,5"`,
		`min="MIN_INPUT_TRIM" max="MAX_INPUT_TRIM"`,
		`min="MIN_EQ_DB" max="MAX_SOMETHING"`, `min="min_eq_db" max="MAX_EQ_DB"`,
		`min="0" max="1" skew="SOME_SKEW"`, `min="0" max="1" skew="log_skew"`, `min="0" max="LOG_SKEW"`, `min="0" max="1" skew="MAX_EQ_DB"`,
		`min="0" max="1" skew="0"`, `min="0" max="1" skew="-1"`, `min="0" max="1" skew="NaN"`, `min="0" max="1" skew="Inf"`,
		`min="0" max="1" xValues="0,1"`, `min="0" max="1" yValues="0,1"`,
		`min="0" max="1" xValues="0,1" yValues="0,1,2"`,
		`xValues="0" yValues="0"`, `xValues="," yValues=","`,
		`xValues="0,0.9" yValues="0,1"`, `xValues="0.1,1" yValues="0,1"`, `xValues="0,2" yValues="0,1"`,
		`xValues="0,0.5,0.5,1" yValues="0,1,2,3"`, `xValues="0,0.5,1" yValues="0,2,1"`, `xValues="0,0.5,1" yValues="0,0,1"`,
		`xValues="0,1" yValues="1,0"`, `xValues="0,x" yValues="0,1"`, `xValues="0,NaN,1" yValues="0,1,2"`,
		`xValues="0,1" yValues="-1.7e308,1.7e308"`,
	} {
		t.Run(attrs, func(t *testing.T) {
			p := parseParam(t, `type="float" `+attrs)
			if p.Scaled() || p.Interpolated() || p.Min != 0 || p.Max != 0 || !p.Settable() {
				t.Errorf("param = %+v", p)
			}
			if v, err := p.Encode(0); !errors.Is(err, quadcortex.ErrInvalid) {
				t.Errorf("Encode(0) = %v, %v", v, err)
			}
			if real, ok := p.Decode(0); ok {
				t.Errorf("Decode(0) = %v", real)
			}
		})
	}
	// With a curve that can't be used, nothing tells what the default is.
	if p := parseParam(t, `type="float" xValues="0,1" yValues="1,0" defaultValue="0.5"`); p.HasDefault || p.Default != 0 {
		t.Errorf("param = %+v", p)
	}
}

func TestParamSettable(t *testing.T) {
	for typ, want := range map[string]struct{ settable, scaled bool }{
		"float": {true, true}, "switch": {true, true}, "fader": {true, true}, "newKnob": {true, true},
		"grMeter": {false, true}, "meter": {false, true},
		"string": {false, false}, "empty": {false, false}, "": {false, false},
	} {
		p := parseParam(t, fmt.Sprintf(`type=%q min="0" max="1" steps="2" stepNames="a,b" defaultValue="0"`, typ))
		if p.Settable() != want.settable || p.Scaled() != want.scaled {
			t.Errorf("type %q: Settable %v, Scaled %v", typ, p.Settable(), p.Scaled())
		}
		for what, encode := range map[string]func() (float64, error){
			"Encode":      func() (float64, error) { return p.Encode(1) },
			"EncodeLabel": func() (float64, error) { return p.EncodeLabel("b") },
		} {
			if v, err := encode(); (err == nil) != want.settable || (err != nil && !errors.Is(err, quadcortex.ErrInvalid)) {
				t.Errorf("type %q: %s = %v, %v", typ, what, v, err)
			}
		}
		if real, ok := p.Decode(0.5); ok != want.scaled {
			t.Errorf("type %q: Decode = %v, %v", typ, real, ok)
		}
	}
	if p := parseParam(t, `min="0" max="1"`); p.Settable() { // no type at all
		t.Errorf("param = %+v", p)
	}
}

func TestParamDynamic(t *testing.T) {
	const selector = `type="comboBox" min="0" max="2" defaultValue="1" steps="3" stepNames="a,b,c" `
	const curve = `type="float" xValues="0,1" yValues="0,5" defaultValue="0" `
	// model 1 has the parameter itself, model 2 inherits it, and model 3
	// puts it in the place of a plain one.
	const models = `<Model id="1"><Parameter name="P" %[1]s/></Model><Model id="2" clones="1"/>
		<Model id="4"><Parameter name="P" type="float" min="0" max="1"/></Model>
		<Model id="3" clones="4"><Parameter name="P" replaces="0" %[1]s/></Model>`
	for _, tt := range []struct {
		attrs string
		want  bool
	}{
		{selector + `dynamic="true"`, true},
		{selector + `dynamic=" true "`, true},
		{curve + `dynamic="true"`, true},
		{selector + `dynamic="false"`, false},
		{selector + `dynamic=""`, false},
		{selector, false},
		{curve, false},
	} {
		c := parseModels(t, fmt.Sprintf(models, tt.attrs))
		for _, id := range []quadcortex.ModelID{1, 2, 3} {
			m, _ := c.Model(id)
			if len(m.Params) != 1 {
				t.Fatalf("%s: model %d = %+v", tt.attrs, id, m)
			}
			p := m.Params[0]
			if p.Dynamic != tt.want || p.Scaled() == tt.want || p.HasDefault == tt.want || !p.Settable() {
				t.Errorf("%s: model %d: %+v", tt.attrs, id, p)
			}
			if !tt.want {
				continue
			}
			if p.Labels != nil || p.Steps != 0 || p.Min != 0 || p.Max != 0 || p.Interpolated() {
				t.Errorf("%s: model %d: %+v", tt.attrs, id, p)
			}
			if v, err := p.Encode(0); !errors.Is(err, quadcortex.ErrInvalid) {
				t.Errorf("%s: Encode(0) = %v, %v", tt.attrs, v, err)
			}
			if v, err := p.EncodeLabel("a"); !errors.Is(err, quadcortex.ErrInvalid) {
				t.Errorf("%s: EncodeLabel(a) = %v, %v", tt.attrs, v, err)
			}
			if real, ok := p.Decode(0); ok {
				t.Errorf("%s: Decode(0) = %v", tt.attrs, real)
			}
			if label, ok := p.LabelAt(0); ok {
				t.Errorf("%s: LabelAt(0) = %q", tt.attrs, label)
			}
		}
	}
}

func TestParamLabels(t *testing.T) {
	for attrs, want := range map[string][]string{
		`steps="3" stepNames="Low,Mid,High"`:      {"Low", "Mid", "High"},
		`steps=" 3 " stepNames=" Low, Mid ,High"`: {"Low", "Mid", "High"},
		`steps="1" stepNames="Only"`:              {"Only"},
		`steps="3" stepNames="Low,,High"`:         {"Low", "", "High"},
		`steps="2" stepNames="Low,Mid,High"`:      nil,
		`steps="4" stepNames="Low,Mid,High"`:      nil,
		`steps="x" stepNames="Low,Mid,High"`:      nil,
		`steps="-3" stepNames="Low,Mid,High"`:     nil,
		`stepNames="Low,Mid,High"`:                nil,
		`steps="1" stepNames=""`:                  nil,
		`steps="1"`:                               nil,
	} {
		if p := parseParam(t, `type="comboBox" `+attrs); !slices.Equal(p.Labels, want) {
			t.Errorf("%s: labels %q, want %q", attrs, p.Labels, want)
		}
	}

	// A selector's labels work without a known range.
	p := parseParam(t, `type="comboBox" steps="4" stepNames="a,b,c,b"`)
	for label, want := range map[string]float64{"a": 0, "b": 1.0 / 3, "c": 2.0 / 3} {
		v, err := p.EncodeLabel(label)
		if err != nil || v != float64(float32(want)) {
			t.Errorf("EncodeLabel(%q) = %v, %v; want %v", label, v, err, want)
		}
		if got, ok := p.LabelAt(v); !ok || got != label {
			t.Errorf("LabelAt(%v) = %q, %v", v, got, ok)
		}
	}
	for v, want := range map[float64]string{0.1: "a", 0.2: "b", 0.45: "b", 0.55: "c", 1: "b"} {
		if got, ok := p.LabelAt(v); !ok || got != want {
			t.Errorf("LabelAt(%v) = %q, %v; want %q", v, got, ok, want)
		}
	}
	for _, v := range []float64{-0.01, 1.01, math.NaN(), math.Inf(1)} {
		if got, ok := p.LabelAt(v); ok {
			t.Errorf("LabelAt(%v) = %q", v, got)
		}
	}
	if v, err := p.EncodeLabel("A"); !errors.Is(err, quadcortex.ErrInvalid) {
		t.Errorf("EncodeLabel(A) = %v, %v", v, err)
	}
	p = parseParam(t, `type="comboBox" steps="1" stepNames="Only"`)
	if v, err := p.EncodeLabel("Only"); v != 0 || err != nil {
		t.Errorf("EncodeLabel(Only) = %v, %v", v, err)
	}
	if got, ok := p.LabelAt(1); got != "Only" || !ok {
		t.Errorf("LabelAt(1) = %q, %v", got, ok)
	}
	p = parseParam(t, `type="float" min="0" max="1"`)
	if v, err := p.EncodeLabel(""); !errors.Is(err, quadcortex.ErrInvalid) {
		t.Errorf("EncodeLabel without labels = %v, %v", v, err)
	}
	if got, ok := p.LabelAt(0); ok {
		t.Errorf("LabelAt without labels = %q", got)
	}
}

func TestParseCatalogueMalformed(t *testing.T) {
	good := fakeqc.PackCatalogue(fakeqc.Catalogue)
	badSum := slices.Clone(good)
	badSum[len(badSum)-8] ^= 1
	const head = `<Models><Category><Model id="1">`
	const tail = `</Model></Category></Models>`
	for name, payload := range map[string][]byte{
		"nil":                nil,
		"not gzip":           []byte("<Models/>"),
		"truncated":          good[:len(good)/2],
		"bad checksum":       badSum,
		"trailing garbage":   append(slices.Clone(good), "garbage"...),
		"other file":         fakeqc.PackFile("Other.xml", fakeqc.Catalogue),
		"too large":          fakeqc.PackCatalogue(head + tail + strings.Repeat(" ", 8<<20)),
		"empty file":         fakeqc.PackCatalogue(""),
		"not XML":            fakeqc.PackCatalogue("hello"),
		"other root":         fakeqc.PackCatalogue(`<Modules/>`),
		"no models":          fakeqc.PackCatalogue(`<Models><Category/></Models>`),
		"cut off":            fakeqc.PackCatalogue(head + `<Parameter name="A"/>`),
		"cut off in a tag":   fakeqc.PackCatalogue(head + `<Parameter name="A`),
		"wrong end tag":      fakeqc.PackCatalogue(head + `</Category></Models>`),
		"undeclared entity":  fakeqc.PackCatalogue(head + `<Parameter name="&x;"/>` + tail),
		"unsupported coding": fakeqc.PackCatalogue(`<?xml version="1.0" encoding="EBCDIC"?>` + head + tail),
	} {
		if c, err := quadcortex.ParseCatalogue(payload); c != nil || !errors.Is(err, quadcortex.ErrCatalogue) {
			t.Errorf("%s: %v, %v", name, c, err)
		}
	}

	// Large but allowed.
	if _, err := quadcortex.ParseCatalogue(fakeqc.PackCatalogue(head + tail + strings.Repeat(" ", 7<<20))); err != nil {
		t.Error(err)
	}
	if _, err := quadcortex.ParseCatalogue(fakeqc.PackFile("./dir/ModelRepo.xml", head+tail)); err != nil {
		t.Error(err)
	}
}

// FuzzParseCatalogue feeds the input as a payload and as the XML in one. It
// must not panic, and what it accepts must convert consistently. When
// fuzzing, pass -fuzzminimizetime 20x: the engine otherwise spends most of its
// time shrinking inputs.
func FuzzParseCatalogue(f *testing.F) {
	f.Add(fakeqc.PackCatalogue(fakeqc.Catalogue))
	f.Add([]byte(fakeqc.Catalogue))
	for _, attrs := range []string{
		`type="float" min="0" max="1" skew="1e-300"`,
		`type="float" min="-1" max="5e-324" skew="1e300"`,
		`type="float" xValues="0,1e-300,1" yValues="0,1,2" defaultValue="0.5"`,
		`type="comboBox" steps="2" stepNames="a,b"`,
	} {
		f.Add([]byte(`<Models><Category><Model id="1"><Parameter name="A" ` + attrs + `/></Model><Model id="2" clones="1"><Parameter replaces="0" ` + attrs + `/></Model></Category></Models>`))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, payload := range [][]byte{b, fakeqc.PackCatalogue(string(b))} {
			c, err := quadcortex.ParseCatalogue(payload)
			if (c == nil) != (err != nil) || (err != nil && !errors.Is(err, quadcortex.ErrCatalogue)) {
				t.Fatalf("%v, %v", c, err)
			}
			if err != nil {
				continue
			}
			for _, id := range []quadcortex.ModelID{1, 2, 4000, 7000, 7001} {
				m, _ := c.Model(id)
				for i, p := range m.Params {
					if p.Index != i {
						t.Errorf("index %d at %d", p.Index, i)
					}
					for _, v := range []float64{0, 0.3, 1} {
						p.LabelAt(v)
						real, ok := p.Decode(v)
						if ok != p.Scaled() || !(real >= p.Min && real <= p.Max) {
							t.Errorf("%+v: Decode(%v) = %v, %v", p, v, real, ok)
						}
						w, err := p.Encode(real)
						if (err == nil) != (p.Scaled() && p.Settable()) || !(w >= 0 && w <= 1) {
							t.Errorf("%+v: Encode(%v) = %v, %v", p, real, w, err)
						}
					}
					if p.Scaled() && p.Settable() {
						checkEnds(t, p)
					}
				}
			}
		}
	})
}

func TestDeviceCatalogue(t *testing.T) {
	for seq, reads := range map[quadcortex.ConnectSequence]int{
		quadcortex.CortexControl: 1, // during the connect
		quadcortex.WithReadBurst: 0,
		quadcortex.Minimal:       0,
	} {
		t.Run(seq.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := fakeqc.New(fakeqc.Options{})
				d := connect(t, u, quadcortex.WithConnectSequence(seq))
				if n := len(sent[*pb.ModelRepoMessage](u)); n != reads {
					t.Errorf("%d ModelRepo READs during the connect, want %d", n, reads)
				}

				// Concurrent callers share one READ and one catalogue.
				var wg sync.WaitGroup
				cats := make([]*quadcortex.Catalogue, 8)
				for i := range cats {
					wg.Go(func() {
						c, err := d.Catalogue(t.Context())
						if err != nil {
							t.Error(err)
							return
						}
						cats[i] = c
						if m, ok := c.Model(7000); !ok || len(m.Params) != 4 {
							t.Errorf("Model(7000) = %+v, %v", m, ok)
						}
					})
				}
				wg.Wait()
				for _, c := range cats {
					if c == nil || c != cats[0] {
						t.Errorf("catalogues %p and %p", c, cats[0])
					}
				}
				if n := len(sent[*pb.ModelRepoMessage](u)); n != 1 {
					t.Errorf("%d ModelRepo READs, want 1", n)
				}

				b, _ := d.State().Block(cellLast)
				m, ok := cats[0].Model(b.Model)
				if !ok {
					t.Fatalf("no model %d", b.Model)
				}
				p := m.Params[0]
				v, err := p.Encode(-63)
				if err != nil {
					t.Fatal(err)
				}
				if err := d.SetParameter(t.Context(), cellLast, p.Index, v); err != nil {
					t.Fatal(err)
				}
				if b, _ := d.State().Block(cellLast); b.Params[0].Value != v {
					t.Errorf("value %v, want %v", b.Params[0].Value, v)
				}
				checkHost(t, u)

				// It's in memory: closing doesn't take it away.
				d.Close()
				if c, err := d.Catalogue(t.Context()); c != cats[0] || err != nil {
					t.Errorf("after Close: %p, %v", c, err)
				}
			})
		})
	}
}

func TestDeviceCatalogueErrors(t *testing.T) {
	for _, seq := range []quadcortex.ConnectSequence{quadcortex.CortexControl, quadcortex.Minimal} {
		for name, payload := range map[string][]byte{"garbage": []byte("garbage"), "no payload": {}} {
			t.Run(seq.String()+" "+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					u := fakeqc.New(fakeqc.Options{ModelRepo: payload})
					d := connect(t, u, quadcortex.WithConnectSequence(seq))
					defer d.Close()
					for range 2 {
						c, err := d.Catalogue(t.Context())
						var op *quadcortex.OpError
						if c != nil || !errors.Is(err, quadcortex.ErrCatalogue) || !errors.As(err, &op) || op.Op != "Catalogue" {
							t.Errorf("Catalogue = %v, %v", c, err)
						}
					}
					// The session is fine.
					if err := d.SetScene(t.Context(), quadcortex.SceneB); err != nil {
						t.Error(err)
					}
					checkHost(t, u)
				})
			})
		}
	}

	t.Run("not read yet", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			u := fakeqc.New(fakeqc.Options{})
			d := connect(t, u, quadcortex.WithConnectSequence(quadcortex.Minimal))
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := d.Catalogue(ctx); !errors.Is(err, context.Canceled) {
				t.Errorf("canceled: %v", err)
			}
			d.Close()
			if _, err := d.Catalogue(t.Context()); !errors.Is(err, quadcortex.ErrClosed) {
				t.Errorf("closed: %v", err)
			}
		})
	})
}
