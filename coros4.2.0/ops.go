package quadcortex

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// write describes one state-changing request (protocol.md 9).
type write struct {
	op  string
	msg proto.Message // the request, without request ID
	// ack recognises the acknowledgement among the messages that carry the
	// request's ID.
	ack     func(*inbound) bool
	timeout time.Duration
	// Without an acknowledgement, confirm reads these types back and
	// checks whether the state shows the change.
	confirm []wire.Type
	check   func(State) bool
}

// do sends a write and waits for its acknowledgement. Without one, it reads
// the state back (protocol.md 5.4): a write the state shows is a success,
// otherwise ErrNotAcknowledged; if reading back fails, ErrUnconfirmedWrite.
func (d *Device) do(ctx context.Context, w write) error {
	if err := d.lockOp(ctx); err != nil {
		return &OpError{Op: w.op, Err: err}
	}
	defer d.unlockOp()

	rid := d.newID()
	wire.SetRequestID(w.msg, rid)
	c := d.expect(func(in *inbound) bool { return in.rid == rid && w.ack(in) }, false)
	sent, err := d.send(ctx, w.msg)
	if err != nil {
		d.cancelCall(c)
		if sent {
			err = fmt.Errorf("%w (%w)", err, ErrUnconfirmedWrite)
		}
		return &OpError{Op: w.op, RequestID: rid, Err: err}
	}
	_, err = d.wait(ctx, c, w.timeout)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrTimeout) {
		// Canceled or disconnected after sending.
		return &OpError{Op: w.op, RequestID: rid, Err: fmt.Errorf("%w (%w)", err, ErrUnconfirmedWrite)}
	}

	d.log.Debug("quadcortex: no acknowledgement; reading back", "op", w.op, "request_id", rid)
	if err := d.readState(ctx, w.confirm...); err != nil {
		return &OpError{Op: w.op, RequestID: rid, Err: fmt.Errorf("%w: no acknowledgement within %v, and reading back failed: %w", ErrUnconfirmedWrite, w.timeout, err)}
	}
	if !w.check(d.State()) {
		return &OpError{Op: w.op, RequestID: rid, Err: fmt.Errorf("%w: no acknowledgement within %v, and the device does not show the change", ErrNotAcknowledged, w.timeout)}
	}
	return nil
}

func gridAck(action pb.MessageAction_Enum) func(*inbound) bool {
	return func(in *inbound) bool { return in.typ == wire.TypeGrid && in.action == action }
}

func gridUpdate(p *pb.BinaryPreset) *pb.GridMessage {
	return &pb.GridMessage{Action: pb.MessageAction_UPDATE, Preset: p}
}

func floatParam(index int, v float64) *pb.Param {
	return &pb.Param{
		Index:       proto.Uint32(uint32(index)),
		ParamValues: []*pb.ParamValue{{Value: &pb.ParamValue_FloatValue{FloatValue: float32(v)}}},
	}
}

func onOff(on bool) float64 {
	if on {
		return 1
	}
	return 0
}

// SetScene switches the active scene (protocol.md 9.1). It returns when the
// device has echoed the switch.
func (d *Device) SetScene(ctx context.Context, s Scene) error {
	if !s.Valid() {
		return &OpError{Op: "SetScene", Err: invalidf("scene %d", s)}
	}
	return d.do(ctx, write{
		op:      "SetScene",
		msg:     &pb.SceneMessage{Action: pb.MessageAction_UPDATE, SelectedScene: proto.Uint32(uint32(s))},
		ack:     func(in *inbound) bool { return in.typ == wire.TypeScene },
		timeout: d.cfg.timing.reply,
		confirm: []wire.Type{wire.TypeScene},
		check:   func(st State) bool { return st.Scene == s },
	})
}

// RecallPreset loads a preset (protocol.md 9.2). It returns once the device
// has sent the new preset and echoed the request.
//
// The device recalls without asking, even when the live preset has unsaved
// changes; check State().Dirty first and let the user decide. Recalling a
// factory preset (Factory true) is unconfirmed: it was never observed.
func (d *Device) RecallPreset(ctx context.Context, p PresetRef) error {
	if !p.Valid() {
		return &OpError{Op: "RecallPreset", Err: invalidf("preset %v", p)}
	}
	return d.do(ctx, write{
		op: "RecallPreset",
		msg: &pb.SetlistPositionMessage{
			Action:    pb.MessageAction_UPDATE,
			FolderKey: proto.String(p.Setlist),
			Position:  proto.Uint32(uint32(p.Position)),
			IsFactory: proto.Bool(p.Factory),
		},
		ack:     func(in *inbound) bool { return in.typ == wire.TypeSetlistPosition },
		timeout: d.cfg.timing.recallAck,
		confirm: []wire.Type{wire.TypeRecallPreset, wire.TypeSetlistPosition},
		check:   func(st State) bool { return st.Preset == p },
	})
}

// requireBlock returns the block at c from the current state, or an ErrInvalid
// error naming the operation.
func (d *Device) requireBlock(op string, c Cell) (Block, error) {
	if !c.Valid() {
		return Block{}, &OpError{Op: op, Err: invalidf("cell %v", c)}
	}
	b, ok := d.State().Block(c)
	if !ok {
		return Block{}, &OpError{Op: op, Err: invalidf("no block at %v", c)}
	}
	return b, nil
}

// SetBypass bypasses (true) or enables (false) the block at c
// (protocol.md 9.3). It fails with ErrInvalid if the slot is empty.
//
// The device echoes the write only when the state changes; without an echo
// the result is confirmed by reading the preset back. For a column whose
// bypass is per scene (Block.BypassPerScene), which scenes one write changes
// is unconfirmed; the client assumes the active scene.
func (d *Device) SetBypass(ctx context.Context, c Cell, bypassed bool) error {
	if _, err := d.requireBlock("SetBypass", c); err != nil {
		return err
	}
	return d.do(ctx, write{
		op: "SetBypass",
		msg: gridUpdate(&pb.BinaryPreset{Bypass: []*pb.Bypass{{
			Row: proto.Uint32(uint32(c.Row)),
			ColBypass: []*pb.ColBypass{{
				Column:      proto.Uint32(uint32(c.Column)),
				SceneBypass: []*pb.SceneBypass{{Bypass: bypassed}},
			}},
		}}}),
		ack:     gridAck(pb.MessageAction_UPDATE),
		timeout: d.cfg.timing.gridAck,
		confirm: []wire.Type{wire.TypeRecallPreset},
		check: func(st State) bool {
			b, ok := st.Block(c)
			return ok && b.Bypassed == bypassed
		},
	})
}

// SetParameter sets parameter index of the block at c to v
// (protocol.md 9.4). v is a wire value, normally in 0..1; ParamInfo.Encode
// and EncodeLabel make one from what the user sees. It fails with ErrInvalid
// if the slot is empty, the index is out of range or v is not a finite
// number.
//
// For a parameter with one value per scene (Param.PerScene), which scenes one
// write changes is unconfirmed; the client assumes the active scene.
func (d *Device) SetParameter(ctx context.Context, c Cell, index int, v float64) error {
	b, err := d.requireBlock("SetParameter", c)
	if err != nil {
		return err
	}
	if index < 0 || index >= maxParams || (len(b.Params) > 0 && !hasParam(b, index)) {
		return &OpError{Op: "SetParameter", Err: invalidf("block at %v has no parameter %d", c, index)}
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > math.MaxFloat32 {
		return &OpError{Op: "SetParameter", Err: invalidf("value %v", v)}
	}
	want := float32(v)
	return d.do(ctx, write{
		op: "SetParameter",
		msg: gridUpdate(&pb.BinaryPreset{Chains: []*pb.Chain{{
			Row: proto.Uint32(uint32(c.Row)),
			Models: []*pb.Model{{
				Column: proto.Uint32(uint32(c.Column)),
				Params: []*pb.Param{floatParam(index, v)},
			}},
		}}}),
		ack:     gridAck(pb.MessageAction_UPDATE),
		timeout: d.cfg.timing.gridAck,
		confirm: []wire.Type{wire.TypeRecallPreset},
		check: func(st State) bool {
			b, ok := st.Block(c)
			if !ok {
				return false
			}
			for _, p := range b.Params {
				if p.Index == index {
					return float32(p.Value) == want
				}
			}
			return false
		},
	})
}

func hasParam(b Block, index int) bool {
	for _, p := range b.Params {
		if p.Index == index {
			return true
		}
	}
	return false
}

// rowControl writes parameter index of a row's input or output control
// (protocol.md 9.7, 9.8).
func (d *Device) rowControl(ctx context.Context, op string, r Row, output bool, index int, on bool, check func(State) bool) error {
	if !r.Valid() {
		return &OpError{Op: op, Err: invalidf("row %d", r)}
	}
	ctl := []*pb.Model{{Params: []*pb.Param{floatParam(index, onOff(on))}}}
	ch := &pb.Chain{Row: proto.Uint32(uint32(r))}
	if output {
		ch.OutputControl = ctl
	} else {
		ch.InputControl = ctl
	}
	return d.do(ctx, write{
		op:      op,
		msg:     gridUpdate(&pb.BinaryPreset{Chains: []*pb.Chain{ch}}),
		ack:     gridAck(pb.MessageAction_UPDATE),
		timeout: d.cfg.timing.gridAck,
		confirm: []wire.Type{wire.TypeRecallPreset},
		check:   check,
	})
}

// SetOutputMuted mutes or unmutes row r's output (protocol.md 9.7). This is
// also how to silence an input: mute the output of the row it runs through.
// The Quad Cortex has no input mute.
func (d *Device) SetOutputMuted(ctx context.Context, r Row, muted bool) error {
	return d.rowControl(ctx, "SetOutputMuted", r, true, outputMuteParam, muted,
		func(st State) bool { return st.OutputMuted(r) == muted })
}

// SetNoiseGate switches row r's input noise gate on or off
// (protocol.md 9.8). The polarity (1 = on) rests on the owner's account and
// the unsaved-changes flag; it has not been checked by reading the preset
// back on hardware.
func (d *Device) SetNoiseGate(ctx context.Context, r Row, on bool) error {
	return d.rowControl(ctx, "SetNoiseGate", r, false, noiseGateParam, on,
		func(st State) bool { return st.NoiseGate(r) == on })
}

// AddBlock puts a block of the given model in the empty slot c
// (protocol.md 9.5). The device fills in the model's default parameters. It
// fails with ErrInvalid if the slot is occupied or m is 0.
func (d *Device) AddBlock(ctx context.Context, c Cell, m ModelID) error {
	if !c.Valid() {
		return &OpError{Op: "AddBlock", Err: invalidf("cell %v", c)}
	}
	if m == 0 {
		return &OpError{Op: "AddBlock", Err: invalidf("model 0")}
	}
	if b, ok := d.State().Block(c); ok {
		return &OpError{Op: "AddBlock", Err: invalidf("slot %v holds model %d", c, b.Model)}
	}
	return d.do(ctx, write{
		op: "AddBlock",
		msg: gridUpdate(&pb.BinaryPreset{Chains: []*pb.Chain{{
			Row:    proto.Uint32(uint32(c.Row)),
			Models: []*pb.Model{{Column: proto.Uint32(uint32(c.Column)), Hash: proto.Uint32(uint32(m))}},
		}}}),
		ack:     gridAck(pb.MessageAction_UPDATE),
		timeout: d.cfg.timing.gridAck,
		confirm: []wire.Type{wire.TypeRecallPreset},
		check: func(st State) bool {
			b, ok := st.Block(c)
			return ok && b.Model == m
		},
	})
}

// RemoveBlock removes the block at c (protocol.md 9.6). It fails with
// ErrInvalid if the slot is empty.
func (d *Device) RemoveBlock(ctx context.Context, c Cell) error {
	if _, err := d.requireBlock("RemoveBlock", c); err != nil {
		return err
	}
	return d.do(ctx, write{
		op: "RemoveBlock",
		msg: &pb.GridMessage{Action: pb.MessageAction_DELETE, Preset: &pb.BinaryPreset{Chains: []*pb.Chain{{
			Row:    proto.Uint32(uint32(c.Row)),
			Models: []*pb.Model{{Column: proto.Uint32(uint32(c.Column))}},
		}}}},
		ack:     gridAck(pb.MessageAction_DELETE),
		timeout: d.cfg.timing.gridAck,
		confirm: []wire.Type{wire.TypeRecallPreset},
		check: func(st State) bool {
			_, ok := st.Block(c)
			return !ok
		},
	})
}
