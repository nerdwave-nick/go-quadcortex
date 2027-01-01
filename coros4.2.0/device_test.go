package quadcortex_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fakeqc"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fixture"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// Cells of the fake unit's presets (see fakeqc.MakePreset).
var (
	cellFirst     = quadcortex.Cell{Row: quadcortex.Row1A, Column: 0} // model 4000+seed
	cellPerScene  = quadcortex.Cell{Row: quadcortex.Row1A, Column: 3} // parameter 1 per scene
	cellSceneByp  = quadcortex.Cell{Row: quadcortex.Row1A, Column: 4} // bypass per scene
	cellLast      = quadcortex.Cell{Row: quadcortex.Row2B, Column: 7} // model 7000
	cellEmpty     = quadcortex.Cell{Row: quadcortex.Row1A, Column: 1}
	fakeSetlistAt = func(pos int) quadcortex.PresetRef {
		return quadcortex.PresetRef{Setlist: fakeqc.Setlist, Position: pos}
	}
)

// connect connects to u inside a synctest bubble.
func connect(t *testing.T, u *fakeqc.Unit, opts ...quadcortex.Option) *quadcortex.Device {
	t.Helper()
	d, err := quadcortex.Connect(t.Context(), u, opts...)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	return d
}

// drain returns the events delivered so far.
func drain(ch <-chan quadcortex.Event) []quadcortex.Event {
	var out []quadcortex.Event
	for {
		synctest.Wait()
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

func checkHost(t *testing.T, u *fakeqc.Unit) {
	t.Helper()
	if err := u.Err(); err != nil {
		t.Error(err)
	}
}

// sent returns the messages of type typ the host sent.
func sent[M proto.Message](u *fakeqc.Unit) []M {
	var out []M
	for _, m := range u.Received() {
		if x, ok := m.Msg.(M); ok {
			out = append(out, x)
		}
	}
	return out
}

// checkRequestIDs checks that writes carry fresh request IDs from base and
// READs carry none (unless readIDs), KeepAlive an explicit 0 and Connection
// none.
func checkRequestIDs(t *testing.T, u *fakeqc.Unit, base uint64, readIDs bool) {
	t.Helper()
	seen := map[uint64]bool{}
	for _, m := range u.Received() {
		id, ok := wire.RequestID(m.Msg)
		action, _ := wire.Action(m.Msg)
		switch {
		case m.Type == wire.TypeKeepAlive:
			if !ok || id != 0 {
				t.Errorf("KeepAlive request_id = %d, %v; want explicit 0", id, ok)
			}
			continue
		case m.Type == wire.TypeConnection:
			if ok {
				t.Errorf("Connection carries request_id %d", id)
			}
			continue
		case action == pb.MessageAction_READ && !readIDs:
			if ok {
				t.Errorf("%v READ carries request_id %d", m.Type, id)
			}
			continue
		}
		if !ok || id < base || seen[id] {
			t.Errorf("%v %v: request_id %d (present %v, seen %v)", m.Type, action, id, ok, seen[id])
		}
		seen[id] = true
	}
}

func checkConnected(t *testing.T, d *quadcortex.Device, u *fakeqc.Unit) {
	t.Helper()
	id := d.Identity()
	if id != (quadcortex.Identity{Release: "4.2.0", DeviceType: "QC", Name: "Fake Cortex"}) || !id.Supported() {
		t.Errorf("Identity = %+v", id)
	}
	st := d.State()
	if st.Preset != fakeSetlistAt(0) || st.PresetName != "Clean" || st.Scene != quadcortex.SceneA || st.Dirty {
		t.Errorf("State = %+v", st)
	}
	if n := len(st.Blocks()); n != 5 {
		t.Errorf("%d blocks, want 5", n)
	}
	if b, ok := st.Block(cellFirst); !ok || b.Model != 4000 || len(b.Params) != 5 {
		t.Errorf("Block(%v) = %+v, %v", cellFirst, b, ok)
	}
	if _, ok := st.Block(cellEmpty); ok {
		t.Errorf("empty slot reported a block")
	}
	if !st.NoiseGate(quadcortex.Row2A) || st.NoiseGate(quadcortex.Row1A) || st.OutputMuted(quadcortex.Row2B) {
		t.Errorf("row controls: gate 2A %v, gate 1A %v, muted 2B %v",
			st.NoiseGate(quadcortex.Row2A), st.NoiseGate(quadcortex.Row1A), st.OutputMuted(quadcortex.Row2B))
	}
	types := u.ReceivedTypes()
	for _, banned := range []wire.Type{wire.TypeFile, wire.TypeLicense, wire.TypeCloudLogin,
		wire.Type(pb.CortexMessageType_CloudProduct), wire.Type(pb.CortexMessageType_RecentsFavorites),
		wire.TypeGridModelMeter, wire.TypeIOMeter} {
		if slices.Contains(types, banned) {
			t.Errorf("sent %v during connect", banned)
		}
	}
	checkHost(t, u)
}

// messageKinds renders the host's messages as "Type ACTION" (or the
// Connection value), leaving out KeepAlive.
func messageKinds(u *fakeqc.Unit) []string {
	var out []string
	for _, m := range u.Received() {
		switch msg := m.Msg.(type) {
		case *pb.KeepAliveMessage:
			continue
		case *pb.ConnectionMessage:
			out = append(out, fmt.Sprintf("Connection %v", msg.GetConnected()))
			continue
		case *pb.ResetCommsBuffersMessage:
			out = append(out, "ResetCommsBuffers")
			continue
		}
		a, _ := wire.Action(m.Msg)
		out = append(out, m.Type.String()+" "+a.String())
	}
	return out
}

func TestConnectCortexControl(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The unit is busy producing its identity, as on hardware: the
		// default sequence sends nothing while it waits.
		u := fakeqc.New(fakeqc.Options{IdentityDelay: 480 * time.Millisecond})
		d := connect(t, u)
		defer d.Close()

		want := []string{"ResetCommsBuffers", "Version READ", "Version UPDATE", "CPULoad DELETE",
			"Connection false", "Connection true", "ModelRepo READ", "ModuleStats READ"}
		got := messageKinds(u)
		if !slices.Equal(got[:len(want)], want) {
			t.Fatalf("sequence = %v\nwant prefix %v", got, want)
		}
		if n := len(got) - len(want); n != 19 {
			t.Errorf("burst of %d READs, want 19: %v", n, got[len(want):])
		}
		for _, k := range got[len(want):] {
			if !strings.HasSuffix(k, " READ") {
				t.Errorf("burst contains %s", k)
			}
		}
		if dropped := u.Dropped(); len(dropped) != 0 {
			t.Errorf("sent while the unit was busy: %v", dropped)
		}
		ann := sent[*pb.VersionMessage](u)[1]
		if ann.GetCortexControlVersion() != "4.2.0" {
			t.Errorf("announcement = %v", ann)
		}
		if reset := sent[*pb.ResetCommsBuffersMessage](u)[0]; len(reset.GetSessionId()) != 32 {
			t.Errorf("session_id %q", reset.GetSessionId())
		}
		// No KeepAlive before Connection false.
		for _, m := range u.Received() {
			if m.Type == wire.TypeKeepAlive {
				break
			}
			if c, ok := m.Msg.(*pb.ConnectionMessage); ok && c.GetConnected() {
				t.Errorf("Connection true before the first KeepAlive")
			}
		}
		checkRequestIDs(t, u, quadcortex.DefaultRequestIDBase, false)
		checkConnected(t, d, u)
	})
}

func TestConnectBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u, quadcortex.WithConnectSequence(quadcortex.WithReadBurst))
		defer d.Close()
		got := messageKinds(u)
		want := []string{"ResetCommsBuffers", "Version UPDATE", "Connection true", "Version READ"}
		if !slices.Equal(got[:4], want) || len(got) != 4+19 {
			t.Fatalf("sequence = %v", got)
		}
		checkRequestIDs(t, u, quadcortex.DefaultRequestIDBase, false)
		checkConnected(t, d, u)
	})
}

func TestConnectMinimal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u, quadcortex.WithConnectSequence(quadcortex.Minimal), quadcortex.WithRequestIDBase(100),
			quadcortex.WithReadRequestIDs(true))
		defer d.Close()
		want := []string{"ResetCommsBuffers", "Version UPDATE", "Connection true",
			"Version READ", "RecallPreset READ", "SetlistPosition READ", "PresetDirty READ", "Scene READ"}
		if got := messageKinds(u); !slices.Equal(got, want) {
			t.Errorf("sent %v\nwant %v", got, want)
		}
		if id, _ := wire.RequestID(u.Received()[0].Msg); id != 100 {
			t.Errorf("first request_id = %d, want 100", id)
		}
		checkRequestIDs(t, u, 100, true)
		checkConnected(t, d, u)
	})
}

// TestConnectBusyUnit: the burst variants send while the unit is still busy
// with the identity; the requests are lost and Connect names the step.
func TestConnectBusyUnit(t *testing.T) {
	for _, seq := range []quadcortex.ConnectSequence{quadcortex.WithReadBurst, quadcortex.Minimal} {
		t.Run(seq.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := fakeqc.New(fakeqc.Options{IdentityDelay: 480 * time.Millisecond})
				_, err := quadcortex.Connect(t.Context(), u, quadcortex.WithConnectSequence(seq))
				var ce *quadcortex.ConnectError
				if !errors.As(err, &ce) || !errors.Is(err, quadcortex.ErrTimeout) {
					t.Fatalf("err = %v", err)
				}
				if ce.Step != "read RecallPreset" {
					t.Errorf("step %q", ce.Step)
				}
				msg := err.Error()
				for _, part := range []string{"ResetCommsBuffers", "version announcement", "answered: Version", "unanswered:", "RecallPreset"} {
					if !strings.Contains(msg, part) {
						t.Errorf("error lacks %q: %s", part, msg)
					}
				}
				if len(u.Dropped()) == 0 {
					t.Errorf("the unit dropped nothing")
				}
				// Connection false after giving up.
				conns := sent[*pb.ConnectionMessage](u)
				if last := conns[len(conns)-1]; last.Connected == nil || last.GetConnected() {
					t.Errorf("no Connection false after the failure")
				}
			})
		})
	}
}

func TestConnectFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts fakeqc.Options
		want error
		step string
	}{
		{"version rejected", fakeqc.Options{RejectVersion: true}, quadcortex.ErrRejected, "version announcement"},
		{"no version reply", fakeqc.Options{NoVersionReply: true}, quadcortex.ErrTimeout, "version announcement"},
		{"no reset reply", fakeqc.Options{NoResetReplies: -1}, quadcortex.ErrTimeout, "ResetCommsBuffers"},
		{"no reads", fakeqc.Options{IgnoreReads: true}, quadcortex.ErrTimeout, "identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := fakeqc.New(tc.opts)
				start := time.Now()
				d, err := quadcortex.Connect(t.Context(), u)
				if !errors.Is(err, tc.want) || d != nil {
					t.Fatalf("Connect = %v, %v; want %v", d, err, tc.want)
				}
				var oe *quadcortex.OpError
				if !errors.As(err, &oe) || oe.Op != "Connect" {
					t.Errorf("error %v is not an OpError for Connect", err)
				}
				var ce *quadcortex.ConnectError
				if !errors.As(err, &ce) || ce.Step != tc.step {
					t.Errorf("error %v: want failed step %q", err, tc.step)
				}
				if errors.Is(tc.want, quadcortex.ErrTimeout) && time.Since(start) < 10*time.Second {
					t.Errorf("gave up after %v, want at least 10 s", time.Since(start))
				}
				if u.Closed() {
					t.Errorf("Connect closed the transport on failure")
				}
				checkHost(t, u)
			})
		})
	}
}

func TestConnectRetriesReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{NoResetReplies: 1})
		d := connect(t, u)
		defer d.Close()
		resets := sent[*pb.ResetCommsBuffersMessage](u)
		if len(resets) != 2 || resets[0].GetSessionId() == resets[1].GetSessionId() {
			t.Errorf("resets = %v", resets)
		}
	})
}

func TestConnectInvalidOptions(t *testing.T) {
	u := fakeqc.New(fakeqc.Options{})
	for _, opt := range []quadcortex.Option{quadcortex.WithAnnouncedVersion(""), quadcortex.WithConnectSequence(9)} {
		if _, err := quadcortex.Connect(context.Background(), u, opt); !errors.Is(err, quadcortex.ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
	}
	if len(u.Received()) != 0 {
		t.Errorf("sent messages despite invalid options")
	}
}

func TestKeepAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		before := len(sent[*pb.KeepAliveMessage](u))
		time.Sleep(10*time.Second + time.Millisecond)
		kas := sent[*pb.KeepAliveMessage](u)
		if n := len(kas) - before; n != 10 {
			t.Errorf("%d keepalives in 10 s, want 10", n)
		}
		for _, k := range kas {
			if k.GetAction() != pb.MessageAction_UPDATE || k.RequestId == nil || k.GetRequestId() != 0 {
				t.Errorf("keepalive = %v", k)
			}
		}
		// The device pushes nothing while idle here, so the client probes
		// it; its answers keep the session alive.
		time.Sleep(time.Minute)
		if d.Err() != nil {
			t.Errorf("session ended: %v", d.Err())
		}
		d.Close()
		n := len(sent[*pb.KeepAliveMessage](u))
		time.Sleep(5 * time.Second)
		if len(sent[*pb.KeepAliveMessage](u)) != n {
			t.Errorf("keepalives continue after Close")
		}
	})
}

func TestSetScene(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()

		if err := d.SetScene(t.Context(), quadcortex.SceneB); err != nil {
			t.Fatal(err)
		}
		if u.Scene() != 1 || d.State().Scene != quadcortex.SceneB {
			t.Errorf("unit scene %d, client scene %v", u.Scene(), d.State().Scene)
		}
		// 1A/5 is bypassed in scene B only (per-scene bypass).
		if b, _ := d.State().Block(cellSceneByp); !b.Bypassed || !b.BypassPerScene {
			t.Errorf("%v in scene B: %+v", cellSceneByp, b)
		}
		// Per-scene parameter: the active value follows the scene.
		b, _ := d.State().Block(cellPerScene)
		if b.Params[1].Value != float64(u.Param(0, 3, 1)) || !b.Params[1].PerScene {
			t.Errorf("per-scene parameter %v, unit %v", b.Params[1], u.Param(0, 3, 1))
		}
		evs := drain(events)
		if len(evs) != 1 || evs[0] != (quadcortex.SceneChanged{Scene: quadcortex.SceneB, Origin: quadcortex.OriginClient}) {
			t.Errorf("events = %#v", evs)
		}
		if sc := sent[*pb.SceneMessage](u); sc[len(sc)-1].GetSelectedScene() != 1 || sc[len(sc)-1].GetAction() != pb.MessageAction_UPDATE {
			t.Errorf("scene request = %v", sc[len(sc)-1])
		}
		checkHost(t, u)
	})
}

func TestSetSceneWithoutEcho(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{DropAck: func(t wire.Type, _ uint64) bool { return t == wire.TypeScene }})
		d := connect(t, u)
		defer d.Close()
		start := time.Now()
		if err := d.SetScene(t.Context(), quadcortex.SceneD); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) < time.Second {
			t.Errorf("returned after %v, before the echo timeout", time.Since(start))
		}
		if d.State().Scene != quadcortex.SceneD {
			t.Errorf("scene %v", d.State().Scene)
		}
		sc := sent[*pb.SceneMessage](u)
		if last := sc[len(sc)-1]; last.GetAction() != pb.MessageAction_READ {
			t.Errorf("no read-back: last Scene message %v", last)
		}
	})
}

func TestSetBypass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()

		if err := d.SetBypass(t.Context(), cellLast, true); err != nil {
			t.Fatal(err)
		}
		if !u.Bypassed(3, 7) {
			t.Errorf("unit not bypassed")
		}
		b, _ := d.State().Block(cellLast)
		if !b.Bypassed || b.Bypass != [8]bool{true, true, true, true, true, true, true, true} {
			t.Errorf("block = %+v", b)
		}
		time.Sleep(200 * time.Millisecond) // PresetDirty push
		evs := drain(events)
		if len(evs) != 2 {
			t.Fatalf("events = %#v", evs)
		}
		if bc, ok := evs[0].(quadcortex.BlockChanged); !ok || bc.Cell != cellLast || !bc.Block.Bypassed || bc.Empty || bc.Origin != quadcortex.OriginClient {
			t.Errorf("event 0 = %#v", evs[0])
		}
		if evs[1] != (quadcortex.DirtyChanged{Dirty: true}) || !d.State().Dirty {
			t.Errorf("event 1 = %#v", evs[1])
		}

		// Writing it back makes the preset clean again.
		if err := d.SetBypass(t.Context(), cellLast, false); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		evs = drain(events)
		if len(evs) != 2 || evs[1] != (quadcortex.DirtyChanged{Dirty: false}) {
			t.Errorf("events = %#v", evs)
		}

		// The write shape of protocol.md 9.3, coordinates explicit.
		w := sent[*pb.GridMessage](u)[0]
		bp := w.GetPreset().GetBypass()
		if w.GetAction() != pb.MessageAction_UPDATE || len(bp) != 1 || bp[0].Row == nil || bp[0].GetRow() != 3 ||
			len(bp[0].ColBypass) != 1 || bp[0].ColBypass[0].GetColumn() != 7 || len(bp[0].ColBypass[0].SceneBypass) != 1 {
			t.Errorf("write = %v", w)
		}
		checkHost(t, u)
	})
}

// TestSetBypassUnchanged: the device doesn't echo a write that changes
// nothing (protocol.md 9.3); the client confirms by reading back.
func TestSetBypassUnchanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		reads := len(sent[*pb.RecallPresetMessage](u))
		if err := d.SetBypass(t.Context(), cellLast, false); err != nil {
			t.Fatal(err)
		}
		if got := len(sent[*pb.RecallPresetMessage](u)); got != reads+1 {
			t.Errorf("RecallPreset reads %d -> %d, want one read-back", reads, got)
		}
	})
}

func TestWriteFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts func(*fakeqc.Options)
		want []error
	}{
		{"ignored", func(o *fakeqc.Options) { o.IgnoreWrites = true }, []error{quadcortex.ErrNotAcknowledged}},
		{"ignored, no read-back", func(o *fakeqc.Options) { o.IgnoreWrites, o.IgnoreReads = true, true },
			[]error{quadcortex.ErrUnconfirmedWrite, quadcortex.ErrTimeout}},
		{"unplugged", func(o *fakeqc.Options) {}, []error{quadcortex.ErrDisconnected}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := fakeqc.New(fakeqc.Options{})
				d := connect(t, u)
				defer d.Close()
				u.Set(tc.opts)
				if tc.name == "unplugged" {
					u.Unplug()
					synctest.Wait()
				}
				err := d.SetOutputMuted(t.Context(), quadcortex.Row1B, true)
				for _, w := range tc.want {
					if !errors.Is(err, w) {
						t.Errorf("err = %v, want %v", err, w)
					}
				}
				var oe *quadcortex.OpError
				if !errors.As(err, &oe) || oe.Op != "SetOutputMuted" {
					t.Errorf("err %v is not an OpError for SetOutputMuted", err)
				}
				if tc.name != "unplugged" && oe.RequestID < quadcortex.DefaultRequestIDBase {
					t.Errorf("OpError.RequestID = %d", oe.RequestID)
				}
			})
		})
	}
}

func TestWriteCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		u.Set(func(o *fakeqc.Options) { o.IgnoreWrites = true })
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		err := d.SetNoiseGate(ctx, quadcortex.Row1A, true)
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, quadcortex.ErrUnconfirmedWrite) {
			t.Errorf("err = %v, want DeadlineExceeded and ErrUnconfirmedWrite", err)
		}
		// A context that's already done sends nothing.
		n := len(u.Received())
		err = d.SetNoiseGate(ctx, quadcortex.Row1A, true)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, quadcortex.ErrUnconfirmedWrite) {
			t.Errorf("err = %v, want only DeadlineExceeded", err)
		}
		if len(sent[*pb.GridMessage](u)) != 1 || len(u.Received()) < n {
			t.Errorf("a write was sent with a done context")
		}
	})
}

func TestSetParameter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		if err := d.SetParameter(t.Context(), cellFirst, 2, 0.25); err != nil {
			t.Fatal(err)
		}
		if u.Param(0, 0, 2) != 0.25 {
			t.Errorf("unit value %v", u.Param(0, 0, 2))
		}
		b, _ := d.State().Block(cellFirst)
		if p := b.Params[2]; p.Index != 2 || p.Value != 0.25 || p.Values[7] != 0.25 {
			t.Errorf("param = %+v", p)
		}

		// A per-scene parameter changes in the active scene only.
		before, _ := d.State().Block(cellPerScene)
		if err := d.SetParameter(t.Context(), cellPerScene, 1, 0.75); err != nil {
			t.Fatal(err)
		}
		after, _ := d.State().Block(cellPerScene)
		want := before.Params[1].Values
		want[0] = 0.75
		if after.Params[1].Values != want {
			t.Errorf("values %v, want %v", after.Params[1].Values, want)
		}
		checkHost(t, u)
	})
}

// sidechain returns the parameter of the fake unit's sidechain model at c.
func sidechain(t *testing.T, st quadcortex.State, c quadcortex.Cell) quadcortex.Param {
	t.Helper()
	b, ok := st.Block(c)
	if !ok || b.Model != fakeqc.SidechainHash || len(b.Params) != 5 {
		t.Fatalf("Block(%v) = %+v, %v", c, b, ok)
	}
	for i, p := range b.Params {
		if (p.Sources != nil) != (i == fakeqc.SidechainParam) {
			t.Errorf("parameter %d: sources %+v", i, p.Sources)
		}
	}
	return b.Params[fakeqc.SidechainParam]
}

func TestSources(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{Silent: true})
		u.UnitAddBlock(0, 1, fakeqc.SidechainHash) // before the session
		u.Set(func(o *fakeqc.Options) { o.Silent = false })
		d := connect(t, u)
		defer d.Close()

		// With the live preset: three fixed sources and the five blocks.
		first := sidechain(t, d.State(), cellEmpty)
		last := quadcortex.Source{Name: "Block 7000", IsBlock: true, Cell: cellLast}
		if n := len(first.Sources); n != 8 || first.Sources[0] != (quadcortex.Source{Name: "Off"}) || first.Sources[7] != last {
			t.Errorf("sources = %+v", first.Sources)
		}
		if k, ok := first.Source(); k != 0 || !ok {
			t.Errorf("Source = %d, %v", k, ok)
		}

		// The catalogue says that there is a list to expect.
		cat, err := d.Catalogue(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		m, _ := cat.Model(fakeqc.SidechainHash)
		for _, p := range m.Params {
			if p.Dynamic != (p.Index == fakeqc.SidechainParam) {
				t.Errorf("parameter %+v", p)
			}
		}

		v, err := first.EncodeSource(7)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.SetParameter(t.Context(), cellEmpty, first.Index, v); err != nil {
			t.Fatal(err)
		}
		if k, ok := sidechain(t, d.State(), cellEmpty).Source(); k != 7 || !ok {
			t.Errorf("after the write: Source = %d, %v", k, ok)
		}

		// A block added elsewhere, itself with a list, changes this one.
		events, stop := d.Subscribe()
		defer stop()
		changed := func() (cells []quadcortex.Cell) {
			for _, ev := range drain(events) {
				if bc, ok := ev.(quadcortex.BlockChanged); ok {
					cells = append(cells, bc.Cell)
				}
			}
			return cells
		}
		added := quadcortex.Cell{Row: quadcortex.Row2A, Column: 6}
		if err := d.AddBlock(t.Context(), added, fakeqc.SidechainHash); err != nil {
			t.Fatal(err)
		}
		if cells := changed(); !slices.Equal(cells, []quadcortex.Cell{added, cellEmpty}) {
			t.Errorf("added: changes at %v", cells)
		}
		for cell, other := range map[quadcortex.Cell]quadcortex.Cell{cellEmpty: added, added: cellEmpty} {
			p := sidechain(t, d.State(), cell)
			has := func(c quadcortex.Cell) bool {
				return slices.ContainsFunc(p.Sources, func(s quadcortex.Source) bool { return s.IsBlock && s.Cell == c })
			}
			if len(p.Sources) != 9 || !has(other) || has(cell) {
				t.Errorf("%v: sources %+v", cell, p.Sources)
			}
		}

		// Removed on the unit.
		u.UnitRemoveBlock(2, 6)
		if cells := changed(); !slices.Equal(cells, []quadcortex.Cell{added, cellEmpty}) {
			t.Errorf("removed: changes at %v", cells)
		}
		if p := sidechain(t, d.State(), cellEmpty); !slices.Equal(p.Sources, first.Sources) {
			t.Errorf("sources %+v, want %+v", p.Sources, first.Sources)
		}

		// Reading the same again changes nothing.
		if err := d.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if cells := changed(); cells != nil {
			t.Errorf("refresh: changes at %v", cells)
		}

		// A selector without its list: nothing to choose, and no error.
		u.Push(&pb.GridMessage{Action: pb.MessageAction_UPDATE, Preset: &pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(2), Models: []*pb.Model{{
			Column: proto.Uint32(6), Hash: proto.Uint32(fakeqc.SidechainHash),
			Params: []*pb.Param{{Index: proto.Uint32(1), ParamValues: []*pb.ParamValue{{Value: &pb.ParamValue_FloatValue{}}}}},
		}}}}}})
		synctest.Wait()
		if b := blockAt(d.State(), added); len(b.Params) != 1 || b.Params[0].Sources != nil || !m.Params[b.Params[0].Index].Dynamic {
			t.Errorf("block = %+v", b)
		}
		checkHost(t, u)
	})
}

// TestSourcesReread: lists that change without a value for every scene make
// the client read the live preset, once for all of them (protocol.md 7.9).
func TestSourcesReread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{SourcePerScene: true})
		d := connect(t, u)
		defer d.Close()
		reads := func() int { return len(sent[*pb.RecallPresetMessage](u)) }
		base := reads()
		other := quadcortex.Cell{Row: quadcortex.Row1B, Column: 0}
		if err := d.AddBlock(t.Context(), cellEmpty, fakeqc.SidechainHash); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		if n := reads(); n != base {
			t.Errorf("%d re-reads after a block whose list came with every value", n-base)
		}
		if err := d.AddBlock(t.Context(), other, fakeqc.SidechainHash); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		if n := reads(); n != base+1 {
			t.Errorf("%d re-reads after the first list changed, want 1", n-base)
		}
		// Choose the last source in scene A; the other scenes stay "Off".
		for _, c := range []quadcortex.Cell{cellEmpty, other} {
			p := sidechain(t, d.State(), c)
			v, err := p.EncodeSource(len(p.Sources) - 2)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.SetParameter(t.Context(), c, p.Index, v); err != nil {
				t.Fatal(err)
			}
		}
		base = reads()
		check := func(when string) {
			t.Helper()
			for _, c := range []quadcortex.Cell{cellEmpty, other} {
				p := sidechain(t, d.State(), c)
				r, col := int(c.Row), int(c.Column)
				if len(p.Sources) != 10 || !p.PerScene || p.Value != float64(u.Param(r, col, p.Index)) || p.Value == 0 || p.Values[1] != 0 {
					t.Errorf("%s: %v: %+v", when, c, p)
				}
			}
		}

		// Both lists change at once.
		events, stop := d.Subscribe()
		defer stop()
		u.UnitAddBlock(2, 6, 16005)
		synctest.Wait()
		check("after the re-read")
		time.Sleep(10 * time.Second)
		if n := reads(); n != base+1 {
			t.Errorf("%d re-reads, want 1", n-base)
		}
		last := map[quadcortex.Cell]quadcortex.Block{}
		for _, ev := range drain(events) {
			if bc, ok := ev.(quadcortex.BlockChanged); ok {
				last[bc.Cell] = bc.Block
			}
		}
		if p := last[other].Params[fakeqc.SidechainParam]; p.Value == 0 || p.Value != p.Value || p.Values[1] != 0 {
			t.Errorf("last event has %+v", p)
		}

		// Changes that come during the pause after a re-read get their own.
		u.UnitRemoveBlock(2, 6)
		synctest.Wait()
		u.UnitAddBlock(2, 6, 18)
		time.Sleep(10 * time.Second)
		check("after the pause")
		if n := reads(); n != base+3 {
			t.Errorf("%d re-reads, want 3", n-base)
		}

		// While the unit doesn't answer, the values are unknown, not old.
		u.Set(func(o *fakeqc.Options) { o.IgnoreReads = true })
		u.UnitRemoveBlock(2, 6)
		time.Sleep(5 * time.Second)
		if p := sidechain(t, d.State(), cellEmpty); p.Value == p.Value || p.Values[1] == p.Values[1] || len(p.Sources) != 9 {
			t.Errorf("no answer: %+v", p)
		}
		// The next change tries again.
		u.Set(func(o *fakeqc.Options) { o.IgnoreReads = false })
		u.UnitAddBlock(2, 6, 18)
		time.Sleep(10 * time.Second)
		check("after the failure")
		checkHost(t, u)
	})
}

// TestSourcesConcurrent: callers may use and modify what snapshots and events
// give them while the unit changes the lists (run with -race).
func TestSourcesConcurrent(t *testing.T) {
	u := fakeqc.New(fakeqc.Options{})
	d := connect(t, u)
	defer d.Close()
	if err := d.AddBlock(t.Context(), cellEmpty, fakeqc.SidechainHash); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				b, ok := d.State().Block(cellEmpty)
				if !ok {
					t.Error("no block")
					return
				}
				p := b.Params[fakeqc.SidechainParam]
				if n := len(p.Sources); (n != 8 && n != 9) || p.Sources[0].Name != "Off" {
					t.Errorf("sources = %+v", p.Sources)
					return
				}
				for i := range p.Sources {
					p.Sources[i].Name = "mine"
				}
			}
		})
	}
	for range 50 {
		u.UnitAddBlock(2, 6, 16005)
		u.UnitRemoveBlock(2, 6)
	}
	if err := d.Refresh(t.Context()); err != nil {
		t.Error(err)
	}
	close(done)
	wg.Wait()
}

func TestRowControls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()

		if err := d.SetOutputMuted(t.Context(), quadcortex.Row2B, true); err != nil {
			t.Fatal(err)
		}
		if u.OutputParam(3, 2) != 1 || !d.State().OutputMuted(quadcortex.Row2B) {
			t.Errorf("mute: unit %v, client %v", u.OutputParam(3, 2), d.State().OutputMuted(quadcortex.Row2B))
		}
		if err := d.SetNoiseGate(t.Context(), quadcortex.Row2A, false); err != nil {
			t.Fatal(err)
		}
		if u.InputParam(2, 1) != 0 || d.State().NoiseGate(quadcortex.Row2A) {
			t.Errorf("gate: unit %v, client %v", u.InputParam(2, 1), d.State().NoiseGate(quadcortex.Row2A))
		}
		evs := drain(events)
		want := []quadcortex.Event{
			quadcortex.RowChanged{Row: quadcortex.Row2B, OutputMuted: true, NoiseGate: false, Origin: quadcortex.OriginClient},
			quadcortex.RowChanged{Row: quadcortex.Row2A, OutputMuted: false, NoiseGate: false, Origin: quadcortex.OriginClient},
		}
		if !slices.Equal(evs, want) {
			t.Errorf("events = %#v", evs)
		}
		// Request shape: no hash, no column, the parameter index explicit.
		gm := sent[*pb.GridMessage](u)
		oc := gm[0].GetPreset().GetChains()[0].GetOutputControl()[0]
		if oc.Hash != nil || oc.Column != nil || oc.Params[0].GetIndex() != 2 || oc.Params[0].ParamValues[0].GetFloatValue() != 1 {
			t.Errorf("mute write = %v", gm[0])
		}
		ic := gm[1].GetPreset().GetChains()[0].GetInputControl()[0]
		if ic.Params[0].GetIndex() != 1 || ic.Params[0].ParamValues[0].GetFloatValue() != 0 {
			t.Errorf("gate write = %v", gm[1])
		}
		checkHost(t, u)
	})
}

func TestAddRemoveBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()

		if err := d.AddBlock(t.Context(), cellEmpty, 16005); err != nil {
			t.Fatal(err)
		}
		b, ok := d.State().Block(cellEmpty)
		if !ok || b.Model != 16005 || len(b.Params) != 5 || u.Model(0, 1) != 16005 {
			t.Errorf("after add: %+v %v (unit %d)", b, ok, u.Model(0, 1))
		}
		if err := d.RemoveBlock(t.Context(), cellEmpty); err != nil {
			t.Fatal(err)
		}
		if _, ok := d.State().Block(cellEmpty); ok || u.Model(0, 1) != 0 {
			t.Errorf("block still there")
		}
		time.Sleep(200 * time.Millisecond)
		var changes []quadcortex.BlockChanged
		for _, ev := range drain(events) {
			if bc, ok := ev.(quadcortex.BlockChanged); ok {
				changes = append(changes, bc)
			}
		}
		if len(changes) != 2 || changes[0].Empty || changes[0].Block.Model != 16005 || !changes[1].Empty {
			t.Errorf("block events = %#v", changes)
		}
		if del := sent[*pb.GridMessage](u)[1]; del.GetAction() != pb.MessageAction_DELETE {
			t.Errorf("remove request = %v", del)
		}
		checkHost(t, u)
	})
}

func TestRecallPreset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()

		if err := d.RecallPreset(t.Context(), fakeSetlistAt(1)); err != nil {
			t.Fatal(err)
		}
		st := d.State()
		if st.Preset != fakeSetlistAt(1) || st.PresetName != "Crunch" || st.Scene != quadcortex.SceneB {
			t.Errorf("state = %+v", st)
		}
		if b, _ := st.Block(cellFirst); b.Model != 4001 {
			t.Errorf("block %v model %d, want 4001", cellFirst, b.Model)
		}
		evs := drain(events)
		last := evs[len(evs)-1]
		if last != (quadcortex.PresetChanged{Preset: fakeSetlistAt(1), Name: "Crunch", Origin: quadcortex.OriginClient}) {
			t.Errorf("last event = %#v (all: %#v)", last, evs)
		}
		if !slices.Contains(evs, quadcortex.Event(quadcortex.SceneChanged{Scene: quadcortex.SceneB, Origin: quadcortex.OriginClient})) {
			t.Errorf("no SceneChanged in %#v", evs)
		}
		req := sent[*pb.SetlistPositionMessage](u)
		r := req[len(req)-1]
		if r.FolderKey == nil || r.Position == nil || r.IsFactory == nil || r.GetIsFactory() {
			t.Errorf("recall request = %v", r)
		}
		checkHost(t, u)
	})
}

func TestInvalidArguments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		ctx := t.Context()
		n := len(u.ReceivedTypes())
		for name, err := range map[string]error{
			"scene":        d.SetScene(ctx, 8),
			"preset":       d.RecallPreset(ctx, quadcortex.PresetRef{}),
			"bypass cell":  d.SetBypass(ctx, quadcortex.Cell{Row: 4}, true),
			"bypass empty": d.SetBypass(ctx, cellEmpty, true),
			"param index":  d.SetParameter(ctx, cellFirst, 9, 0.5),
			"param NaN":    d.SetParameter(ctx, cellFirst, 0, nan()),
			"param empty":  d.SetParameter(ctx, cellEmpty, 0, 0.5),
			"mute row":     d.SetOutputMuted(ctx, 4, true),
			"gate row":     d.SetNoiseGate(ctx, 9, true),
			"add occupied": d.AddBlock(ctx, cellFirst, 1),
			"add model 0":  d.AddBlock(ctx, cellEmpty, 0),
			"remove empty": d.RemoveBlock(ctx, cellEmpty),
		} {
			if !errors.Is(err, quadcortex.ErrInvalid) {
				t.Errorf("%s: err = %v, want ErrInvalid", name, err)
			}
		}
		if got := len(u.ReceivedTypes()); got != n {
			t.Errorf("invalid calls sent %d messages", got-n)
		}
	})
}

func blockAt(st quadcortex.State, c quadcortex.Cell) quadcortex.Block {
	b, _ := st.Block(c)
	return b
}

func nan() float64 {
	var zero float64
	return zero / zero
}

// TestUnitChanges: changes made on the unit arrive as pushes without
// request_id and update the state (protocol.md 8.1).
func TestUnitChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()
		unit := quadcortex.OriginUnit

		u.UnitSelectScene(2)
		if evs := drain(events); len(evs) != 1 || evs[0] != (quadcortex.SceneChanged{Scene: quadcortex.SceneC, Origin: unit}) {
			t.Errorf("scene: %#v", evs)
		}

		u.UnitSetBypass(3, 7, true)
		time.Sleep(200 * time.Millisecond)
		evs := drain(events)
		if len(evs) != 2 || evs[0].(quadcortex.BlockChanged).Origin != unit || evs[1] != (quadcortex.DirtyChanged{Dirty: true}) {
			t.Errorf("bypass: %#v", evs)
		}

		u.UnitSetOutputMuted(1, true)
		if evs := drain(events); len(evs) != 1 || evs[0] != (quadcortex.RowChanged{Row: quadcortex.Row1B, OutputMuted: true, Origin: unit}) {
			t.Errorf("mute: %#v", evs)
		}

		u.UnitAddBlock(2, 6, 16005)
		synctest.Wait()
		if b, ok := d.State().Block(quadcortex.Cell{Row: quadcortex.Row2A, Column: 6}); !ok || b.Model != 16005 {
			t.Errorf("add: %+v %v", b, ok)
		}
		u.UnitRemoveBlock(2, 6)
		synctest.Wait()
		if _, ok := d.State().Block(quadcortex.Cell{Row: quadcortex.Row2A, Column: 6}); ok {
			t.Errorf("remove: block still there")
		}
		time.Sleep(200 * time.Millisecond)
		drain(events)

		u.UnitRecall(2)
		evs = drain(events)
		// The unit pushes no PresetDirty after a recall made on it; the
		// client reads the flag.
		n := len(evs)
		if n < 2 || evs[n-2] != (quadcortex.PresetChanged{Preset: fakeSetlistAt(2), Name: "Lead", Origin: unit}) ||
			evs[n-1] != (quadcortex.DirtyChanged{Dirty: false}) {
			t.Errorf("recall: events %#v", evs)
		}
		st := d.State()
		if st.Dirty || st.Scene != quadcortex.SceneC || st.OutputMuted(quadcortex.Row1B) {
			t.Errorf("after recall: %+v", st)
		}
		checkHost(t, u)
	})
}

// TestFixturePushes feeds the captured device pushes (testdata) to the
// client as raw reports.
func TestFixturePushes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()
		push := func(name string) []quadcortex.Event {
			for _, r := range fixture.MustLoad(name).Reports {
				u.PushReport(r)
			}
			return drain(events)
		}
		unit := quadcortex.OriginUnit

		if evs := push("unit-scene-push"); len(evs) != 1 || evs[0] != (quadcortex.SceneChanged{Scene: quadcortex.SceneG, Origin: unit}) {
			t.Errorf("scene push: %#v", evs)
		}
		evs := push("unit-bypass-push")
		if len(evs) != 1 || evs[0].(quadcortex.BlockChanged).Cell != cellLast || !blockAt(d.State(), cellLast).Bypassed {
			t.Errorf("bypass push: %#v", evs)
		}
		if evs := push("unit-output-mute-push"); len(evs) != 1 || evs[0] != (quadcortex.RowChanged{Row: quadcortex.Row2B, OutputMuted: true, Origin: unit}) {
			t.Errorf("mute push: %#v", evs)
		}
		if evs := push("presetdirty-dirty-push"); len(evs) != 1 || evs[0] != (quadcortex.DirtyChanged{Dirty: true}) {
			t.Errorf("dirty push: %#v", evs)
		}
		if evs := push("presetdirty-clean-push"); len(evs) != 1 || evs[0] != (quadcortex.DirtyChanged{Dirty: false}) {
			t.Errorf("clean push: %#v", evs)
		}
		u.UnitAddBlock(2, 6, 16005)
		drain(events)
		evs = push("unit-block-delete-push")
		if len(evs) != 1 || !evs[0].(quadcortex.BlockChanged).Empty {
			t.Errorf("delete push: %#v", evs)
		}
		evs = push("unit-preset-switch-setlistposition-reencoded")
		want := quadcortex.PresetChanged{Preset: quadcortex.PresetRef{Setlist: "/media/p4/Presets/Example Setlist", Position: 1}, Name: "Clean", Origin: unit}
		if len(evs) != 1 || evs[0] != want {
			t.Errorf("preset push: %#v", evs)
		}
		// The (synthetic) gzip RecallPreset frame carries explicit
		// coordinates and request_id 45, which isn't ours.
		evs = push("recallpreset-gzip-reencoded")
		st := d.State()
		if st.PresetName != "Example Preset" || len(evs) == 0 {
			t.Errorf("recall push: name %q, %d events", st.PresetName, len(evs))
		}
		for _, ev := range evs {
			if bc, ok := ev.(quadcortex.BlockChanged); ok && bc.Origin != quadcortex.OriginOtherHost {
				t.Errorf("origin %v, want other-host", bc.Origin)
			}
		}
		if b, ok := st.Block(quadcortex.Cell{Row: quadcortex.Row1A, Column: 0}); !ok || b.Model != 4000 || len(b.Params) != 6 {
			t.Errorf("recalled block: %+v %v", b, ok)
		}
	})
}

// TestTolerance: noise, foreign replies and garbage don't disturb the
// session (protocol.md 2.5, 3, 4, 8).
func TestTolerance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()
		before := d.State()

		u.Push(&pb.GlobalTempoMessage{Action: pb.MessageAction_UPDATE, MetronomeStatus: &pb.MetronomeStatusUpdate{CurrentBeat: 2}})
		u.Push(&pb.CPULoadMessage{Action: pb.MessageAction_UPDATE, CpuTotalLoad: proto.Float32(40)})
		meter := &pb.GridMessage{Action: pb.MessageAction_UPDATE, UpdateType: pb.GridMessage_METER_UPDATE.Enum(), Preset: &pb.BinaryPreset{
			Chains: []*pb.Chain{{Row: proto.Uint32(2), InputControl: []*pb.Model{{Params: []*pb.Param{{Index: proto.Uint32(1), ParamValues: []*pb.ParamValue{{Value: &pb.ParamValue_FloatValue{FloatValue: 0}}}}}}}}},
		}}
		u.Push(meter)
		u.PushFrame(wire.Frame{Type: wire.TypeLicense, Encrypted: true, Payload: []byte{0, 0}})
		u.PushFrame(wire.Frame{Type: 99, Payload: []byte{8, 1}})
		u.PushFrame(wire.Frame{Type: wire.TypeScene, Payload: []byte{0xff, 0xff, 0xff}})
		bad := make([]byte, wire.ReportSize)
		bad[0], bad[1], bad[2] = wire.DeviceReportID, 200, 0xc0
		u.PushReport(bad)
		orphan := make([]byte, wire.ReportSize)
		orphan[0], orphan[1], orphan[2] = wire.DeviceReportID, 10, 0x80
		u.PushReport(orphan)
		other := make([]byte, wire.ReportSize)
		other[0], other[1], other[2] = 0x05, 4, 0xc0
		u.PushReport(other)
		// The device's own Version READ asking for our version.
		u.Push(&pb.VersionMessage{Action: pb.MessageAction_READ})
		// Another host's disconnect echo must not end our session.
		u.Push(&pb.ConnectionMessage{Connected: proto.Bool(false)})

		if evs := drain(events); len(evs) != 0 {
			t.Errorf("events from noise: %#v", evs)
		}
		after := d.State()
		if after.Scene != before.Scene || after.NoiseGate(quadcortex.Row2A) != before.NoiseGate(quadcortex.Row2A) || d.Err() != nil {
			t.Errorf("state changed by noise")
		}

		// A reply to another host's request (Cortex Control numbers from 1).
		u.Push(&pb.SceneMessage{Action: pb.MessageAction_UPDATE, RequestId: proto.Uint64(7), SelectedScene: proto.Uint32(5)})
		if evs := drain(events); len(evs) != 1 || evs[0] != (quadcortex.SceneChanged{Scene: quadcortex.SceneF, Origin: quadcortex.OriginOtherHost}) {
			t.Errorf("foreign reply: %#v", evs)
		}

		// The session still works.
		if err := d.SetScene(t.Context(), quadcortex.SceneA); err != nil {
			t.Error(err)
		}
	})
}

// TestUnapplicablePush: a push the client can't apply makes it re-read the
// state (protocol.md 8.1).
func TestUnapplicablePush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		n := len(sent[*pb.RecallPresetMessage](u))
		u.Push(&pb.GridMessage{Action: pb.MessageAction_UPDATE, Preset: &pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(9)}}}})
		time.Sleep(100 * time.Millisecond)
		if got := len(sent[*pb.RecallPresetMessage](u)); got != n+1 {
			t.Errorf("RecallPreset reads %d -> %d, want a refresh", n, got)
		}
		if d.Err() != nil {
			t.Error(d.Err())
		}
	})
}

func TestRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()
		// Changes the client never hears about.
		u.Set(func(o *fakeqc.Options) { o.Silent = true })
		u.UnitSelectScene(4)
		u.UnitSetOutputMuted(0, true)
		u.Set(func(o *fakeqc.Options) { o.Silent = false })

		if err := d.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		st := d.State()
		if st.Scene != quadcortex.SceneE || !st.OutputMuted(quadcortex.Row1A) {
			t.Errorf("state after refresh: scene %v, muted %v", st.Scene, st.OutputMuted(quadcortex.Row1A))
		}
		evs := drain(events)
		if !slices.Contains(evs, quadcortex.Event(quadcortex.SceneChanged{Scene: quadcortex.SceneE, Origin: quadcortex.OriginClient})) {
			t.Errorf("events = %#v", evs)
		}
		for _, ev := range evs {
			if _, ok := ev.(quadcortex.PresetChanged); ok {
				t.Errorf("refresh reported a preset change: %#v", ev)
			}
		}
	})
}

// TestConcurrentOperations runs operations from many goroutines while
// foreign replies arrive; every request must be matched to its own reply.
func TestConcurrentOperations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		ctx := t.Context()
		var wg sync.WaitGroup
		errs := make(chan error, 64)
		for i := range 8 {
			wg.Go(func() {
				for j := range 4 {
					var err error
					switch (i + j) % 4 {
					case 0:
						err = d.SetParameter(ctx, cellFirst, i%5, float64(i)/10)
					case 1:
						err = d.SetOutputMuted(ctx, quadcortex.Row(i%4), j%2 == 0)
					case 2:
						err = d.SetScene(ctx, quadcortex.Scene(i))
					case 3:
						_ = d.State()
						err = d.Refresh(ctx)
					}
					if err != nil {
						errs <- err
					}
				}
			})
		}
		wg.Go(func() {
			for k := range 20 {
				u.Push(&pb.GridMessage{Action: pb.MessageAction_UPDATE, RequestId: proto.Uint64(uint64(k + 1)), Preset: &pb.BinaryPreset{}})
				time.Sleep(3 * time.Millisecond)
			}
		})
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
		// The state agrees with the unit.
		st := d.State()
		if uint32(st.Scene) != u.Scene() {
			t.Errorf("scene: client %v, unit %d", st.Scene, u.Scene())
		}
		for r := range quadcortex.Row(4) {
			if st.OutputMuted(r) != (u.OutputParam(int(r), 2) == 1) {
				t.Errorf("row %v mute disagrees", r)
			}
		}
		ids := map[uint64]bool{}
		for _, m := range u.Received() {
			if id, ok := wire.RequestID(m.Msg); ok && id != 0 {
				if ids[id] {
					t.Errorf("request_id %d reused", id)
				}
				ids[id] = true
			}
		}
		checkHost(t, u)
	})
}

func TestDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		defer stop()
		u.Unplug()
		<-d.Done()
		evs := drain(events)
		if len(evs) != 1 {
			t.Fatalf("events = %#v", evs)
		}
		dc, ok := evs[0].(quadcortex.Disconnected)
		if !ok || !errors.Is(dc.Err, quadcortex.ErrDisconnected) || !errors.Is(d.Err(), quadcortex.ErrDisconnected) {
			t.Errorf("event %#v, Err %v", evs[0], d.Err())
		}
		if _, open := <-events; open {
			t.Errorf("channel open after Disconnected")
		}
		if !u.Closed() {
			t.Errorf("transport not released")
		}
		if err := d.SetScene(t.Context(), quadcortex.SceneB); !errors.Is(err, quadcortex.ErrDisconnected) {
			t.Errorf("op after disconnect: %v", err)
		}
		late, stopLate := d.Subscribe()
		defer stopLate()
		if ev := <-late; !errors.Is(ev.(quadcortex.Disconnected).Err, quadcortex.ErrDisconnected) {
			t.Errorf("late subscriber got %#v", ev)
		}
	})
}

func TestSilentDevice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		u.Set(func(o *fakeqc.Options) { o.Silent = true })
		start := time.Now()
		<-d.Done()
		if el := time.Since(start); el < 30*time.Second || el > 32*time.Second {
			t.Errorf("gave up after %v, want about 30 s", el)
		}
		if !errors.Is(d.Err(), quadcortex.ErrDisconnected) {
			t.Errorf("Err = %v", d.Err())
		}
		probes := 0
		for _, m := range sent[*pb.PresetDirtyMessage](u) {
			if m.GetAction() == pb.MessageAction_READ {
				probes++
			}
		}
		if probes < 3 { // the connect read plus at least two probes
			t.Errorf("%d PresetDirty READs, want probes", probes)
		}
	})
}

func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		events, stop := d.Subscribe()
		defer stop()
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		conns := sent[*pb.ConnectionMessage](u)
		if last := conns[len(conns)-1]; last.Connected == nil || last.GetConnected() || u.Connected() {
			t.Errorf("last Connection = %v", last)
		}
		if !u.Closed() {
			t.Errorf("transport not closed")
		}
		evs := drain(events)
		if len(evs) != 1 || !errors.Is(evs[0].(quadcortex.Disconnected).Err, quadcortex.ErrClosed) {
			t.Errorf("events = %#v", evs)
		}
		if err := d.Close(); err != nil {
			t.Errorf("second Close: %v", err)
		}
		if err := d.SetScene(t.Context(), quadcortex.SceneB); !errors.Is(err, quadcortex.ErrClosed) {
			t.Errorf("op after Close: %v", err)
		}
		if !errors.Is(d.Err(), quadcortex.ErrClosed) {
			t.Errorf("Err = %v", d.Err())
		}
	})
}

// TestCloseInterruptsOperation: Close during a pending write ends it.
func TestCloseInterruptsOperation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		u.Set(func(o *fakeqc.Options) { o.IgnoreWrites = true })
		errc := make(chan error, 1)
		go func() { errc <- d.SetScene(context.Background(), quadcortex.SceneC) }()
		time.Sleep(100 * time.Millisecond)
		d.Close()
		err := <-errc
		if !errors.Is(err, quadcortex.ErrClosed) || !errors.Is(err, quadcortex.ErrUnconfirmedWrite) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestSubscriberStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		d := connect(t, u)
		defer d.Close()
		events, stop := d.Subscribe()
		// Many events, nobody reading: the reader must not stall.
		for i := range 100 {
			u.UnitSelectScene(uint32(i % 8))
		}
		synctest.Wait()
		if err := d.SetScene(t.Context(), quadcortex.SceneB); err != nil {
			t.Fatal(err)
		}
		stop()
		for range events { // drains what was buffered, then closes
		}
		stop() // idempotent
	})
}
