package quadcortex

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fixture"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

func decodeFixture(t *testing.T, name string) proto.Message {
	t.Helper()
	fx := fixture.MustLoad(name)
	ra := wire.NewReassembler(fx.Reports[0][0], 0)
	var data []byte
	for _, r := range fx.Reports {
		var err error
		if data, err = ra.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	f, err := wire.ParseFrame(data)
	if err != nil {
		t.Fatal(err)
	}
	m, err := wire.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func gridMsg(p *pb.BinaryPreset) *pb.GridMessage {
	return &pb.GridMessage{Action: pb.MessageAction_UPDATE, Preset: p}
}

func fv(v float32) *pb.ParamValue {
	return &pb.ParamValue{Value: &pb.ParamValue_FloatValue{FloatValue: v}}
}

func TestApplyFullPresetExplicitCoordinates(t *testing.T) {
	var s deviceState
	evs, ok := s.apply(decodeFixture(t, "recallpreset-gzip-reencoded"), applyInfo{origin: OriginOtherHost})
	if !ok || len(evs) == 0 {
		t.Fatalf("apply: ok=%v, %d events", ok, len(evs))
	}
	st := s.snapshot()
	if st.PresetName != "Example Preset" {
		t.Errorf("name %q", st.PresetName)
	}
	b, ok := st.Block(Cell{Row1A, 0})
	if !ok || b.Model != 4000 || b.Params[0].Value != float64(float32(0.323833)) {
		t.Errorf("block = %+v", b)
	}
}

func TestApplyGridEdgeCases(t *testing.T) {
	base := func() *deviceState {
		s := &deviceState{}
		p := &pb.BinaryPreset{Chains: []*pb.Chain{{
			Models: []*pb.Model{{Hash: proto.Uint32(7), Params: []*pb.Param{
				{ParamValues: []*pb.ParamValue{fv(0.1)}},
				{SceneMode: proto.Bool(true), ParamValues: []*pb.ParamValue{fv(0), fv(1), fv(2), fv(3), fv(4), fv(5), fv(6), fv(7)}},
			}}},
		}}}
		if _, ok := s.apply(&pb.RecallPresetMessage{Action: pb.MessageAction_UPDATE, Preset: p}, applyInfo{}); !ok {
			t.Fatal("base preset not applied")
		}
		return s
	}
	cell := Cell{Row1A, 0}

	for name, msg := range map[string]proto.Message{
		"row out of range":     gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(4)}}}),
		"column out of range":  gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Column: proto.Uint32(8)}}}}}),
		"three scene bypasses": gridMsg(&pb.BinaryPreset{Bypass: []*pb.Bypass{{ColBypass: []*pb.ColBypass{{SceneBypass: make([]*pb.SceneBypass, 3)}}}}}),
		"three values":         gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Params: []*pb.Param{{ParamValues: []*pb.ParamValue{fv(1), fv(2), fv(3)}}}}}}}}),
		"delete with bypass":   &pb.GridMessage{Action: pb.MessageAction_DELETE, Preset: &pb.BinaryPreset{Bypass: []*pb.Bypass{{}}}},
		"grid READ":            &pb.GridMessage{Action: pb.MessageAction_READ, Preset: &pb.BinaryPreset{}},
		"scene 8":              &pb.SceneMessage{Action: pb.MessageAction_UPDATE, SelectedScene: proto.Uint32(8)},
		"param index too big":  gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Params: []*pb.Param{{Index: proto.Uint32(5000)}}}}}}}),
	} {
		if _, ok := base().apply(msg, applyInfo{}); ok {
			t.Errorf("%s: applied", name)
		}
	}

	// An int value counts; a string value is ignored.
	s := base()
	s.apply(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Params: []*pb.Param{
		{ParamValues: []*pb.ParamValue{{Value: &pb.ParamValue_IntValue{IntValue: 3}}}},
		{Index: proto.Uint32(1), ParamValues: []*pb.ParamValue{{Value: &pb.ParamValue_StringValue{StringValue: "x"}}}},
	}}}}}}), applyInfo{})
	b, _ := s.snapshot().Block(cell)
	if b.Params[0].Value != 3 || b.Params[1].Values[1] != 1 {
		t.Errorf("params = %+v", b.Params)
	}

	// A single value for a per-scene parameter sets the active scene only.
	s = base()
	s.scene = SceneC
	s.apply(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Params: []*pb.Param{
		{Index: proto.Uint32(1), ParamValues: []*pb.ParamValue{fv(9)}},
	}}}}}}), applyInfo{})
	b, _ = s.snapshot().Block(cell)
	if b.Params[1].Values != [8]float64{0, 1, 9, 3, 4, 5, 6, 7} || b.Params[1].Value != 9 {
		t.Errorf("per-scene param = %+v", b.Params[1])
	}

	// Hash 0 empties a slot; a parameter update for an empty slot is ignored.
	s = base()
	evs, ok := s.apply(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Hash: proto.Uint32(0)}}}}}), applyInfo{})
	if _, there := s.snapshot().Block(cell); there || !ok || len(evs) != 1 || !evs[0].(BlockChanged).Empty {
		t.Errorf("hash 0: block still there or events %#v", evs)
	}
	if evs, ok := s.apply(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Params: []*pb.Param{{ParamValues: []*pb.ParamValue{fv(1)}}}}}}}}), applyInfo{}); !ok || len(evs) != 0 {
		t.Errorf("update of empty slot: ok=%v events %#v", ok, evs)
	}

	// The same hash merges; parameters without values keep theirs.
	s = base()
	s.apply(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Models: []*pb.Model{{Hash: proto.Uint32(7), Params: []*pb.Param{{DynamicSteps: []string{"a"}}}}}}}}), applyInfo{})
	if b, _ := s.snapshot().Block(cell); b.Params[0].Value != float64(float32(0.1)) {
		t.Errorf("metadata update lost the value: %+v", b.Params[0])
	}
}
