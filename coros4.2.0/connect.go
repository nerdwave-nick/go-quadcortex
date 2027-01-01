package quadcortex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// stateReads are the reads that fill State (protocol.md 7.2-7.5), in the
// order Cortex Control sends them.
var stateReads = []wire.Type{wire.TypeRecallPreset, wire.TypeSetlistPosition, wire.TypePresetDirty, wire.TypeScene}

// burstReads is Cortex Control's READ burst (protocol.md 6.1) without the
// File, CloudProduct and RecentsFavorites messages (protocol.md 6.3).
var burstReads = []wire.Type{
	wire.TypeUndoRedo,
	wire.TypeIOSettings,
	wire.TypeGeneralSettings,
	wire.Type(pb.CortexMessageType_ShowGigView),
	wire.TypeMode,
	wire.Type(pb.CortexMessageType_GlobalEQ),
	wire.TypeMasterVolume,
	wire.TypeModelPreset,
	wire.Type(pb.CortexMessageType_CompilerInhibitedModules),
	wire.TypeRecallPreset,
	wire.Type(pb.CortexMessageType_NewModels),
	wire.Type(pb.CortexMessageType_PinnedModels),
	wire.Type(pb.CortexMessageType_DefaultParameters),
	wire.TypeGlobalTempo,
	wire.TypeSetlistPosition,
	wire.TypePresetDirty,
	wire.TypeScene,
	wire.Type(pb.CortexMessageType_BulkOperation),
	wire.Type(pb.CortexMessageType_Updater),
}

// connectLog records the connect steps for the error of a failed connect.
type connectLog struct {
	done []string
}

// step runs one connect step. On failure it returns a *ConnectError naming
// the step and the steps completed before it.
func (l *connectLog) step(name string, f func() (string, error)) error {
	start := time.Now()
	what, err := f()
	if err != nil {
		return &ConnectError{Step: name, Completed: append([]string(nil), l.done...), Err: err}
	}
	entry := fmt.Sprintf("%s (%v", name, time.Since(start).Round(time.Millisecond))
	if what != "" {
		entry += ": " + what
	}
	l.done = append(l.done, entry+")")
	return nil
}

func (d *Device) connect(ctx context.Context) error {
	var l connectLog
	tm := &d.cfg.timing

	// ResetCommsBuffers, answered with our session ID. One retry with a new
	// session ID on timeout (protocol.md 6.3).
	if err := l.step("ResetCommsBuffers", func() (string, error) {
		var err error
		for range 2 {
			session := newSessionID()
			var in *inbound
			in, err = d.request(ctx, func(rid uint64) proto.Message {
				return &pb.ResetCommsBuffersMessage{RequestId: &rid, SessionId: &session}
			}, func(in *inbound) bool {
				m, ok := in.msg.(*pb.ResetCommsBuffersMessage)
				return ok && m.GetSessionId() == session
			}, tm.connectReply)
			if in != nil {
				return "answered", nil
			}
			if !errors.Is(err, ErrTimeout) {
				break
			}
		}
		return "", err
	}); err != nil {
		return err
	}

	if d.cfg.sequence == CortexControl {
		return d.connectCortexControl(ctx, &l)
	}
	return d.connectBurst(ctx, &l)
}

// connectCortexControl follows Cortex Control's order (protocol.md 6.1),
// one step at a time.
func (d *Device) connectCortexControl(ctx context.Context, l *connectLog) error {
	tm := &d.cfg.timing

	// Ask for the identity and wait for it; the device's own Version READ
	// follows right after it.
	var asked *call
	if err := l.step("identity", func() (string, error) {
		asked = d.expect(versionRequest, false)
		in, err := d.send1(ctx, readRequest(wire.TypeVersion, d.readID()), identityReply, tm.connectReply)
		if err != nil {
			d.cancelCall(asked)
			return "", err
		}
		return describeReply(in), nil
	}); err != nil {
		return err
	}

	// Answer the device's version request with the announcement.
	if err := l.step("version announcement", func() (string, error) {
		note := "the device asked for our version"
		if _, err := d.wait(ctx, asked, tm.versionRequest); err != nil {
			if !errors.Is(err, ErrTimeout) {
				return "", err
			}
			note = "the device didn't ask for our version; announced anyway"
		}
		return d.announce(ctx, note)
	}); err != nil {
		return err
	}

	// Clear an old CPU load subscription, Connection false, keepalive, and
	// a moment later Connection true.
	if err := l.step("connection", func() (string, error) {
		if _, err := d.send(ctx, &pb.CPULoadMessage{Action: pb.MessageAction_DELETE, RequestId: proto.Uint64(d.newID())}); err != nil {
			return "", err
		}
		if _, err := d.send(ctx, &pb.ConnectionMessage{Connected: proto.Bool(false)}); err != nil {
			return "", err
		}
		d.startKeepAlive()
		if err := d.sleep(ctx, tm.ccPause); err != nil {
			return "", err
		}
		if _, err := d.send(ctx, &pb.ConnectionMessage{Connected: proto.Bool(true)}); err != nil {
			return "", err
		}
		return "sent", nil
	}); err != nil {
		return err
	}

	// The model catalogue: large, kept unparsed for Device.Catalogue.
	if err := l.step("read ModelRepo", func() (string, error) {
		in, err := d.readOne(ctx, wire.TypeModelRepo, tm.connectReply)
		if err != nil {
			return "", err
		}
		d.keepCatalogue(in)
		return describeReply(in), nil
	}); err != nil {
		return d.abandon(err)
	}

	if err := l.step("read ModuleStats", func() (string, error) {
		_, err := d.readOne(ctx, wire.Type(pb.CortexMessageType_ModuleStats), tm.optionalReply)
		switch {
		case err == nil:
			return "answered", nil
		case errors.Is(err, ErrTimeout):
			return "no reply; not needed", nil
		}
		return "", err
	}); err != nil {
		return d.abandon(err)
	}

	return d.abandon(d.readBurst(ctx, l, burstReads))
}

// connectBurst announces unasked, connects, then sends the identity READ and
// the state READs without waiting in between (protocol.md 6.2, 6.3).
func (d *Device) connectBurst(ctx context.Context, l *connectLog) error {
	if err := l.step("version announcement", func() (string, error) {
		return d.announce(ctx, "unasked")
	}); err != nil {
		return err
	}
	if _, err := d.send(ctx, &pb.ConnectionMessage{Connected: proto.Bool(true)}); err != nil {
		return &ConnectError{Step: "connection", Completed: l.done, Err: err}
	}
	l.done = append(l.done, "connection (sent)")
	d.startKeepAlive()
	reads := burstReads
	if d.cfg.sequence == Minimal {
		reads = stateReads
	}
	return d.abandon(d.readBurst(ctx, l, append([]wire.Type{wire.TypeVersion}, reads...)))
}

// announce sends the version announcement with a request ID and checks the
// verdict.
func (d *Device) announce(ctx context.Context, note string) (string, error) {
	in, err := d.request(ctx, func(rid uint64) proto.Message {
		return &pb.VersionMessage{
			Action:               pb.MessageAction_UPDATE,
			RequestId:            &rid,
			CortexControlVersion: proto.String(d.cfg.version),
		}
	}, nil, d.cfg.timing.connectReply)
	if err != nil {
		return "", err
	}
	if !in.msg.(*pb.VersionMessage).GetCortexControlVersionValid() {
		return "", fmt.Errorf("%w: version %q not accepted", ErrRejected, d.cfg.version)
	}
	return note + "; version accepted", nil
}

// readBurst sends READs for the given types, gap apart, and waits for the
// replies the client needs. The step's error lists which READs were
// answered.
func (d *Device) readBurst(ctx context.Context, l *connectLog, types []wire.Type) error {
	needed := map[wire.Type]bool{wire.TypeVersion: true}
	for _, t := range stateReads {
		needed[t] = true
	}
	type pending struct {
		t   wire.Type
		c   *call
		got bool
	}
	reads := make([]*pending, len(types))
	defer func() {
		for _, p := range reads {
			if p != nil {
				d.cancelCall(p.c)
			}
		}
	}()
	answered := func() string {
		var yes, no []string
		for _, p := range reads {
			if p == nil {
				continue
			}
			if !p.got {
				select {
				case <-p.c.done:
					p.got = true
				default:
				}
			}
			if p.got {
				yes = append(yes, p.t.String())
			} else {
				no = append(no, p.t.String())
			}
		}
		return fmt.Sprintf("answered: %s; unanswered: %s", list(yes), list(no))
	}

	err := l.step(fmt.Sprintf("send %d READs", len(types)), func() (string, error) {
		for i, t := range types {
			if i > 0 {
				if err := d.sleep(ctx, d.cfg.timing.burstGap); err != nil {
					return "", err
				}
			}
			rid := d.readID()
			match := readReply(t, rid)
			if t == wire.TypeVersion {
				match = identityReply
			}
			reads[i] = &pending{t: t, c: d.expect(match, t != wire.TypeVersion)}
			if _, err := d.send(ctx, readRequest(t, rid)); err != nil {
				return "", err
			}
		}
		return "", nil
	})
	if err != nil {
		return err
	}
	deadline := time.Now().Add(d.cfg.timing.connectReply)
	for _, p := range reads {
		if !needed[p.t] || p.got {
			continue
		}
		var err error
		if _, err = d.wait(ctx, p.c, max(time.Until(deadline), time.Millisecond)); err != nil {
			return &ConnectError{Step: "read " + p.t.String(), Completed: append(l.done, answered()), Err: err}
		}
		p.got = true
	}
	l.done = append(l.done, "replies ("+answered()+")")
	return nil
}

// abandon says goodbye after the device was told Connection true, when the
// connect fails later.
func (d *Device) abandon(err error) error {
	if err != nil {
		d.sendBestEffort(&pb.ConnectionMessage{Connected: proto.Bool(false)})
	}
	return err
}

// request sends one message and waits for a reply. build gets a fresh
// request ID; match nil means the reply of the same type carrying that ID.
func (d *Device) request(ctx context.Context, build func(rid uint64) proto.Message, match func(*inbound) bool, timeout time.Duration) (*inbound, error) {
	rid := d.newID()
	m := build(rid)
	if match == nil {
		t, _ := wire.TypeOf(m)
		match = reply(t, rid)
	}
	return d.send1(ctx, m, match, timeout)
}

// readOne sends a READ and waits for its reply.
func (d *Device) readOne(ctx context.Context, t wire.Type, timeout time.Duration) (*inbound, error) {
	rid := d.readID()
	return d.send1(ctx, readRequest(t, rid), readReply(t, rid), timeout)
}

// send1 sends m and waits for the first message that matches.
func (d *Device) send1(ctx context.Context, m proto.Message, match func(*inbound) bool, timeout time.Duration) (*inbound, error) {
	c := d.expect(match, false)
	if _, err := d.send(ctx, m); err != nil {
		d.cancelCall(c)
		return nil, err
	}
	return d.wait(ctx, c, timeout)
}

func (d *Device) startKeepAlive() {
	d.wg.Add(1)
	go d.keepAliveLoop()
}

func describeReply(in *inbound) string {
	s := in.typ.String() + " " + in.action.String()
	if in.rid != 0 {
		s += fmt.Sprintf(" with request_id %d", in.rid)
	} else {
		s += " without request_id"
	}
	return s
}

func list(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}
