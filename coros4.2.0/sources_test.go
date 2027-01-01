package quadcortex

import (
	"errors"
	"math"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
)

// listParam is a Param entry for index 1 with a list and, if given, values.
func listParam(steps, metadata []string, values ...float32) *pb.Param {
	p := &pb.Param{Index: proto.Uint32(1), DynamicSteps: steps, DynamicMetadata: metadata}
	for _, v := range values {
		p.ParamValues = append(p.ParamValues, fv(v))
	}
	return p
}

// slotGrid is a Grid for the slot at row 0, column 2.
func slotGrid(action pb.MessageAction_Enum, hash *uint32, params ...*pb.Param) *pb.GridMessage {
	return &pb.GridMessage{Action: action, Preset: &pb.BinaryPreset{Chains: []*pb.Chain{{
		Row: proto.Uint32(0), Models: []*pb.Model{{Column: proto.Uint32(2), Hash: hash, Params: params}},
	}}}}
}

var sourceCell = Cell{Row1A, 2}

// sourceState is a state from a full preset with one block, model 7, whose
// parameter 1 offers Off, In and a block.
func sourceState(t *testing.T) *deviceState {
	t.Helper()
	s := &deviceState{}
	empty := &pb.Model{Hash: proto.Uint32(0)}
	steps := &pb.Param{ParamValues: []*pb.ParamValue{fv(0.5)},
		DynamicSteps: []string{"Off", "In", "Amp"}, DynamicMetadata: []string{"", "", "R1 C5"}, DynamicIcons: []string{"", "", ""}}
	p := &pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{empty, empty,
		{Hash: proto.Uint32(7), Params: []*pb.Param{{ParamValues: []*pb.ParamValue{fv(0.1)}}, steps}}}}}}
	if _, ok := s.apply(&pb.RecallPresetMessage{Action: pb.MessageAction_UPDATE, Preset: p}, applyInfo{}); !ok {
		t.Fatal("preset not applied")
	}
	return s
}

var presetSources = []Source{{Name: "Off"}, {Name: "In"}, {Name: "Amp", IsBlock: true, Cell: Cell{Row1A, 4}}}

func params(t *testing.T, st State) []Param {
	t.Helper()
	b, ok := st.Block(sourceCell)
	if !ok {
		t.Fatal("no block")
	}
	return b.Params
}

func TestSourcesApply(t *testing.T) {
	update, del := pb.MessageAction_UPDATE, pb.MessageAction_DELETE
	two := []Source{{Name: "Off"}, {Name: "New"}}
	tests := []struct {
		name   string
		msgs   []*pb.GridMessage
		want   []Source
		value  float64
		source int // -1: none
		events int
	}{
		{"with the live preset", nil, presetSources, 0.5, 1, 0},
		{"value alone keeps the list",
			[]*pb.GridMessage{slotGrid(update, nil, listParam(nil, nil, 1))}, presetSources, 1, 2, 1},
		{"other parameter keeps the list",
			[]*pb.GridMessage{slotGrid(update, nil, &pb.Param{Index: proto.Uint32(0), ParamValues: []*pb.ParamValue{fv(1)}})}, presetSources, 0.5, 1, 1},
		{"metadata without steps keeps the list",
			[]*pb.GridMessage{slotGrid(update, nil, listParam(nil, []string{"R1 C1"}))}, presetSources, 0.5, 1, 0},
		{"same hash keeps the list",
			[]*pb.GridMessage{slotGrid(update, proto.Uint32(7))}, presetSources, 0.5, 1, 0},
		{"same list again",
			[]*pb.GridMessage{slotGrid(update, nil, listParam([]string{"Off", "In", "Amp"}, []string{"", "", "R1 C5"}, 0.5))}, presetSources, 0.5, 1, 0},
		{"only a place differs",
			[]*pb.GridMessage{slotGrid(update, nil, listParam([]string{"Off", "In", "Amp"}, []string{"", "", "R1 C6"}, 0.5))},
			[]Source{{Name: "Off"}, {Name: "In"}, {Name: "Amp", IsBlock: true, Cell: Cell{Row1A, 5}}}, 0.5, 1, 1},
		{"value and list together",
			[]*pb.GridMessage{slotGrid(update, nil, listParam([]string{"Off", "New"}, nil, 1))}, two, 1, 1, 1},
		{"longer list, same value resent",
			[]*pb.GridMessage{slotGrid(update, nil, listParam([]string{"Off", "A", "B", "C", "D"}, nil, 0.5))},
			[]Source{{Name: "Off"}, {Name: "A"}, {Name: "B"}, {Name: "C"}, {Name: "D"}}, 0.5, 2, 1},
		{"replaced by another model",
			[]*pb.GridMessage{slotGrid(update, proto.Uint32(8), listParam(nil, nil, 0.5))}, nil, 0.5, -1, 1},
		{"removed and added",
			[]*pb.GridMessage{slotGrid(del, nil), slotGrid(update, nil, listParam([]string{"late"}, nil, 0)), slotGrid(update, proto.Uint32(7), listParam(nil, nil, 0.5))}, nil, 0.5, -1, 2},
		{"added with a list, then the list alone",
			[]*pb.GridMessage{slotGrid(del, nil), slotGrid(update, proto.Uint32(7), listParam([]string{"Off", "New"}, nil, 1)), slotGrid(update, nil, listParam([]string{"Off", "New"}, nil))}, two, 1, 1, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := sourceState(t)
			before := s.snapshot()
			events := 0
			for _, m := range tt.msgs {
				evs, ok := s.apply(m, applyInfo{})
				if !ok {
					t.Fatal("not applied")
				}
				for _, ev := range evs {
					if bc := ev.(BlockChanged); bc.Cell != sourceCell {
						t.Errorf("event %#v", bc)
					}
				}
				events += len(evs)
			}
			ps := params(t, s.snapshot())
			p := ps[len(ps)-1] // a new block of these tests has only this one
			if p.Index != 1 || !slices.Equal(p.Sources, tt.want) || (p.Sources == nil) != (tt.want == nil) || p.Value != tt.value {
				t.Errorf("param = %+v, want sources %+v, value %v", p, tt.want, tt.value)
			}
			if k, ok := p.Source(); ok != (tt.source >= 0) || ok && k != tt.source {
				t.Errorf("Source = %d, %v; want %d", k, ok, tt.source)
			}
			if events != tt.events {
				t.Errorf("%d events, want %d", events, tt.events)
			}
			// A snapshot never changes, and other parameters offer nothing.
			if ps := params(t, before); !slices.Equal(ps[1].Sources, presetSources) || ps[0].Sources != nil {
				t.Errorf("earlier snapshot = %+v", ps)
			}
		})
	}
}

// A list that differs makes the values it comes without unknown, and the state
// due for a re-read (protocol.md 7.9).
func TestSourcesStale(t *testing.T) {
	held := []string{"Off", "A", "B", "C", "D"}
	longer := append(slices.Clone(held), "E")
	all := []float32{0, 0.2, 0.4, 0.6, 0.8, 1, 0, 0.2}
	same := func(v float64) (a [NumScenes]float64) {
		for i := range a {
			a[i] = v
		}
		return a
	}
	each := func(vs []float32) (a [NumScenes]float64) {
		for i, v := range vs {
			a[i] = float64(v)
		}
		return a
	}
	quarters := []float32{0, 0.25, 0.5, 0.75, 1, 0, 0.25, 0.5}
	nan := same(math.NaN())
	oneChanged := each(quarters)
	oneChanged[SceneB] = 1
	invalid := listParam(longer, nil, all...)
	invalid.ParamValues[3] = &pb.ParamValue{Value: &pb.ParamValue_StringValue{StringValue: "x"}}
	for _, tt := range []struct {
		name     string
		perScene bool
		p        *pb.Param
		want     [NumScenes]float64 // NaN: unknown, and due for a re-read
	}{
		{"per scene, one value", true, listParam(longer, nil, 0.2), nan},
		{"per scene, all values", true, listParam(longer, nil, all...), each(all)},
		{"per scene, all but one value", true, invalid, nan},
		{"per scene, no value", true, listParam(longer, nil), nan},
		{"per scene, same list, one value", true, listParam(held, nil, 1), oneChanged},
		{"per scene, same list, no value", true, listParam(held, nil), each(quarters)},
		{"per scene, same names at another place", true, listParam(held, []string{"", "R1 C1"}, 1), nan},
		{"one for all, one value", false, listParam(longer, nil, 0.2), same(float64(float32(0.2)))},
		{"one for all, no value", false, listParam(longer, nil), nan},
		{"one for all, same list, one value", false, listParam(held, nil, 1), same(1)},
		{"one for all, same list, no value", false, listParam(held, nil), same(0)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := sourceState(t)
			s.scene = SceneB
			values := quarters
			if !tt.perScene {
				values = quarters[:1]
			}
			base := listParam(held, nil, values...)
			base.SceneMode = proto.Bool(tt.perScene)
			if _, ok := s.apply(slotGrid(pb.MessageAction_UPDATE, nil, base), applyInfo{}); !ok {
				t.Fatal("base not applied")
			}
			before := s.snapshot()

			stale := math.IsNaN(tt.want[0])
			check := func(ok bool, want [NumScenes]float64, stale bool) {
				t.Helper()
				ps := params(t, s.snapshot())
				p := ps[1]
				if ok == stale || len(ps) != 2 || p.Index != 1 || len(p.Sources) != len(tt.p.DynamicSteps) {
					t.Errorf("applied %v, param %+v", ok, p)
				}
				for i, v := range p.Values {
					if v != want[i] && !(math.IsNaN(v) && math.IsNaN(want[i])) {
						t.Errorf("values %v, want %v", p.Values, want)
						break
					}
				}
				if k, ok := p.Source(); ok == stale || math.IsNaN(p.Value) != stale {
					t.Errorf("value %v, Source = %d, %v", p.Value, k, ok)
				}
			}
			evs, ok := s.apply(slotGrid(pb.MessageAction_UPDATE, nil, tt.p), applyInfo{})
			check(ok, tt.want, stale)
			old, wantEvents := params(t, before)[1], 1
			if old.Values == tt.want && slices.Equal(old.Sources, params(t, s.snapshot())[1].Sources) {
				wantEvents = 0
			}
			if len(evs) != wantEvents {
				t.Errorf("%d events, want %d: %#v", len(evs), wantEvents, evs)
			}
			if !stale {
				return
			}

			// The list once more, or anything else, doesn't bring them back.
			again := listParam(tt.p.DynamicSteps, tt.p.DynamicMetadata)
			evs, ok = s.apply(slotGrid(pb.MessageAction_UPDATE, nil, again), applyInfo{})
			check(ok, nan, true)
			if len(evs) != 0 {
				t.Errorf("events %#v", evs)
			}
			if tt.perScene {
				_, ok = s.apply(slotGrid(pb.MessageAction_UPDATE, nil, listParam(nil, nil, 1)), applyInfo{})
				check(ok, nan, true)
			}
			// A value for every scene does.
			_, ok = s.apply(slotGrid(pb.MessageAction_UPDATE, nil, listParam(nil, nil, 0, 0, 0, 0, 0, 0, 0, 0)), applyInfo{})
			check(ok, same(0), false)
		})
	}
}

func TestSourcesMetadata(t *testing.T) {
	block := func(r Row, c Column) Source { return Source{Name: "x", IsBlock: true, Cell: Cell{r, c}} }
	none := Source{Name: "x"}
	for _, tt := range []struct {
		metadata []string
		want     []Source // for two entries of one name
	}{
		{nil, []Source{none, none}},
		{[]string{}, []Source{none, none}},
		{[]string{"R1 C1"}, []Source{block(0, 0), none}},
		{[]string{"R1 C5", "R4 C8"}, []Source{block(0, 4), block(3, 7)}},
		{[]string{"", "R2 C4", "R3 C3"}, []Source{none, block(1, 3)}},
		{[]string{"R0 C1", "R5 C1"}, []Source{none, none}},
		{[]string{"R1 C0", "R1 C9"}, []Source{none, none}},
		{[]string{"R1 C10", "R11 C1"}, []Source{none, none}},
		{[]string{"R1C5", "R1  C5"}, []Source{none, none}},
		{[]string{"r1 c5", "C5 R1"}, []Source{none, none}},
		{[]string{"R-1 C5", "Rx Cy"}, []Source{none, none}},
		{[]string{"R1 C", "R1 Cé"}, []Source{none, none}},
		{[]string{"R", "\x00\xff C\xff"}, []Source{none, none}},
	} {
		s := sourceState(t)
		if _, ok := s.apply(slotGrid(pb.MessageAction_UPDATE, nil, listParam([]string{"x", "x"}, tt.metadata, 0)), applyInfo{}); !ok {
			t.Errorf("%q: not applied", tt.metadata)
			continue
		}
		if got := params(t, s.snapshot())[1].Sources; !slices.Equal(got, tt.want) {
			t.Errorf("%q: %+v, want %+v", tt.metadata, got, tt.want)
		}
	}
}

func TestParamSource(t *testing.T) {
	for _, n := range []int{1, 2, 3, 22, 45, 200} {
		p := Param{Index: 3, Sources: make([]Source, n)}
		for k := range n {
			v, err := p.EncodeSource(k)
			want := 0.0
			if n > 1 {
				want = float64(float32(float64(k) / float64(n-1)))
			}
			if err != nil || v != want {
				t.Errorf("%d of %d: %v, %v; want %v", k, n, v, err, want)
			}
			// The unit may round the division differently.
			for _, v := range []float32{float32(v), math.Nextafter32(float32(v), 0), math.Nextafter32(float32(v), 1)} {
				p.Value = float64(v)
				if got, ok := p.Source(); !ok || got != k {
					t.Errorf("%d of %d: Source = %d, %v", k, n, got, ok)
				}
			}
		}
		for _, k := range []int{-1, n} {
			if v, err := p.EncodeSource(k); !errors.Is(err, ErrInvalid) {
				t.Errorf("%d of %d: %v, %v", k, n, v, err)
			}
		}
		for _, v := range []float64{0.3, -1, 1.5, math.NaN(), math.Inf(1)} {
			p.Value = v
			if k, ok := p.Source(); ok {
				t.Errorf("%v in %d: Source = %d", v, n, k)
			}
		}
	}
	// A value made for a list of 21 isn't one of a list of 22, but at the ends.
	p := Param{Sources: make([]Source, 22)}
	for k := 1; k < 20; k++ {
		p.Value = float64(float32(k) / 20)
		if got, ok := p.Source(); ok {
			t.Errorf("%d/20 is source %d of 22", k, got)
		}
	}
	p = Param{Sources: make([]Source, 1), Value: 1}
	if k, ok := p.Source(); ok {
		t.Errorf("1 in a list of one: Source = %d", k)
	}
	p = Param{}
	if k, ok := p.Source(); ok {
		t.Errorf("no list: Source = %d", k)
	}
	if v, err := p.EncodeSource(0); !errors.Is(err, ErrInvalid) {
		t.Errorf("no list: EncodeSource = %v, %v", v, err)
	}
}

// Lists are shared inside the client and copied for its users.
func TestSourcesSharing(t *testing.T) {
	s := sourceState(t)
	before := s.snapshot()
	s.apply(slotGrid(pb.MessageAction_UPDATE, nil, listParam(nil, nil, 1)), applyInfo{})
	after := s.snapshot()
	a, b := before.grid[0].slots[2].params[1].sources, after.grid[0].slots[2].params[1].sources
	if before.grid == after.grid || &a[0] != &b[0] {
		t.Error("the snapshots don't share the list")
	}
	params(t, before)[1].Sources[0].Name = "changed"
	for _, st := range []State{before, after} {
		if got := params(t, st)[1].Sources; !slices.Equal(got, presetSources) {
			t.Errorf("a caller changed a snapshot: %+v", got)
		}
	}
}
