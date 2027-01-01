package quadcortex

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// timing holds the protocol's timeouts and intervals (protocol.md 6.4, 10).
type timing struct {
	connectReply   time.Duration // replies during the first seconds
	reply          time.Duration // scene and other short replies
	gridAck        time.Duration // grid write echoes (block removal takes ~0.56 s)
	recallAck      time.Duration // preset recall (~1.1 s)
	readBack       time.Duration // confirming and refreshing reads
	keepAlive      time.Duration
	idleProbe      time.Duration // silence before probing the device
	idleDead       time.Duration // silence before giving up
	disconnectEcho time.Duration
	burstGap       time.Duration // between the READs of the connect burst
	refreshPause   time.Duration // minimum gap between automatic refreshes
	ccPause        time.Duration // Connection false -> true in Cortex Control's order
	versionRequest time.Duration // the device's Version READ after the identity
	optionalReply  time.Duration // replies a connect step waits for but doesn't need
}

var defaultTiming = timing{
	connectReply:   10 * time.Second,
	reply:          time.Second,
	gridAck:        2 * time.Second,
	recallAck:      5 * time.Second,
	readBack:       3 * time.Second,
	keepAlive:      time.Second,
	idleProbe:      10 * time.Second,
	idleDead:       30 * time.Second,
	disconnectEcho: 500 * time.Millisecond,
	burstGap:       5 * time.Millisecond,
	refreshPause:   2 * time.Second,
	ccPause:        580 * time.Millisecond,
	versionRequest: time.Second,
	optionalReply:  time.Second,
}

// Device is a session with a Quad Cortex. Create one with Connect. Its
// methods are safe for concurrent use; operations are serialized so that
// each acknowledgement can be matched to its request.
type Device struct {
	t      Transport
	cfg    config
	log    *slog.Logger
	idBase uint64
	nextID atomic.Uint64

	ctx    context.Context // ends with the session
	cancel context.CancelFunc
	done   chan struct{}
	wg     sync.WaitGroup

	writeMu sync.Mutex    // one frame at a time on the transport
	opSem   chan struct{} // one operation at a time

	lastRx      atomic.Int64 // UnixNano of the last report received
	refreshing  atomic.Bool  // a goroutine is refreshing or pausing
	refreshDue  atomic.Bool  // something happened that needs a refresh
	dirtyReader atomic.Bool
	ready       atomic.Bool // Connect has finished

	mu       sync.Mutex // guards the fields below
	state    deviceState
	identity Identity
	calls    []*call
	subs     map[*subscriber]struct{}
	err      error // why the session ended
	// catalogue parses the model catalogue once; nil until it was read.
	catalogue func() (*Catalogue, error)
	owns      bool // whether the Device closes the transport

	endOnce   sync.Once
	closeOnce sync.Once
	tOnce     sync.Once
	tErr      error
}

// inbound is a decoded device message.
type inbound struct {
	typ    wire.Type
	msg    proto.Message
	rid    uint64 // request_id, 0 when absent or explicitly 0
	action pb.MessageAction_Enum
}

// call waits for a device message that matches.
type call struct {
	match func(*inbound) bool
	read  bool // the message answers a READ
	done  chan *inbound
}

// Connect opens a session on t: it performs the handshake of protocol.md 6.3,
// starts the keepalive and reads the initial state. On success the Device
// owns t and closes it in Close. On failure t is left open for the caller.
func Connect(ctx context.Context, t Transport, opts ...Option) (*Device, error) {
	cfg := defaultConfig()
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.version == "" {
		return nil, &OpError{Op: "Connect", Err: invalidf("empty announced version")}
	}
	if cfg.sequence > Minimal {
		return nil, &OpError{Op: "Connect", Err: invalidf("unknown connect sequence %d", cfg.sequence)}
	}
	d := &Device{
		t:      t,
		cfg:    cfg,
		log:    cfg.log,
		idBase: max(cfg.idBase, 1),
		done:   make(chan struct{}),
		opSem:  make(chan struct{}, 1),
		subs:   map[*subscriber]struct{}{},
	}
	d.nextID.Store(d.idBase)
	d.ctx, d.cancel = context.WithCancel(context.Background())
	d.touch()
	d.wg.Add(1)
	go d.readLoop()

	if err := d.connect(ctx); err != nil {
		d.end(err)
		d.wg.Wait()
		return nil, &OpError{Op: "Connect", Err: err}
	}
	d.mu.Lock()
	d.owns = true
	d.mu.Unlock()
	d.ready.Store(true)
	return d, nil
}

// Close ends the session: it sends Connection connected:false, waits briefly
// for the echo (protocol.md 6.5), stops the keepalive and closes the
// transport. Operations in flight fail with ErrClosed. Close is idempotent;
// later calls return the first call's result.
func (d *Device) Close() error {
	d.closeOnce.Do(func() {
		if d.Err() == nil {
			ctx, cancel := context.WithTimeout(context.Background(), d.cfg.timing.disconnectEcho)
			c := d.expect(func(in *inbound) bool {
				m, ok := in.msg.(*pb.ConnectionMessage)
				return ok && m.Connected != nil && !m.GetConnected()
			}, false)
			if _, err := d.send(ctx, &pb.ConnectionMessage{Connected: proto.Bool(false)}); err == nil {
				if _, err := d.wait(ctx, c, d.cfg.timing.disconnectEcho); err != nil {
					d.log.Debug("quadcortex: no disconnect echo", "err", err)
				}
			} else {
				d.cancelCall(c)
			}
			cancel()
		}
		d.end(ErrClosed)
		d.closeTransport()
		d.wg.Wait()
	})
	return d.tErr
}

// Done returns a channel that is closed when the session ends.
func (d *Device) Done() <-chan struct{} { return d.done }

// Err returns nil while the session is alive. Afterwards it returns
// ErrClosed, or an error wrapping ErrDisconnected with the cause.
func (d *Device) Err() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

// Identity returns the unit's identity, read during Connect.
func (d *Device) Identity() Identity {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.identity
}

// State returns a snapshot of the device's state. It does no I/O.
func (d *Device) State() State {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state.snapshot()
}

// Subscribe returns a channel of events and a function that ends the
// subscription. Events are queued without limit and delivered in order;
// none are dropped. The channel is closed after the Disconnected event, or
// when stop is called. Call stop when done with the channel, unless it has
// been read until closed.
func (d *Device) Subscribe() (events <-chan Event, stop func()) {
	s := newSubscriber()
	d.mu.Lock()
	if d.err != nil {
		s.push(Disconnected{Err: d.err}, true)
	} else {
		d.subs[s] = struct{}{}
	}
	d.mu.Unlock()
	return s.out, func() {
		d.mu.Lock()
		delete(d.subs, s)
		d.mu.Unlock()
		s.cancel()
	}
}

// Refresh re-reads the preset, scene, unsaved-changes flag and live preset
// from the device and delivers events for whatever differs from the state the
// client had. Those events carry OriginClient: the client can't tell who made
// a change it learns about only by reading.
func (d *Device) Refresh(ctx context.Context) error {
	if err := d.lockOp(ctx); err != nil {
		return &OpError{Op: "Refresh", Err: err}
	}
	defer d.unlockOp()
	if err := d.readState(ctx, stateReads...); err != nil {
		return &OpError{Op: "Refresh", Err: err}
	}
	return nil
}

// readState sends READs for the given types and waits for every reply.
func (d *Device) readState(ctx context.Context, types ...wire.Type) error {
	calls := make([]*call, len(types))
	defer func() {
		for _, c := range calls {
			if c != nil {
				d.cancelCall(c)
			}
		}
	}()
	for i, t := range types {
		rid := d.readID()
		calls[i] = d.expect(readReply(t, rid), true)
		if _, err := d.send(ctx, readRequest(t, rid)); err != nil {
			return fmt.Errorf("read %v: %w", t, err)
		}
	}
	for i, c := range calls {
		if _, err := d.wait(ctx, c, d.cfg.timing.readBack); err != nil {
			return fmt.Errorf("read %v: %w", types[i], err)
		}
	}
	return nil
}

// scheduleRefresh re-reads the state in the background after a push the
// client couldn't apply (protocol.md 8.1). One refresh serves every such push
// that arrives before the live preset it reads; a later one gets another.
func (d *Device) scheduleRefresh() {
	d.refreshDue.Store(true)
	if !d.refreshing.CompareAndSwap(false, true) {
		return
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		for {
			for d.refreshDue.Swap(false) {
				if err := d.Refresh(d.ctx); err != nil && d.ctx.Err() == nil {
					d.log.Warn("quadcortex: refresh after unapplicable push failed", "err", err)
				}
				// Don't let a device that keeps sending something we don't
				// understand turn into a stream of refreshes.
				if d.sleep(d.ctx, d.cfg.timing.refreshPause) != nil {
					return // the session ended
				}
			}
			d.refreshing.Store(false)
			// A push may have come in just before that and left it to us.
			if !d.refreshDue.Load() || !d.refreshing.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

// scheduleDirtyRead reads the unsaved-changes flag in the background.
func (d *Device) scheduleDirtyRead() {
	if !d.dirtyReader.CompareAndSwap(false, true) {
		return
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.dirtyReader.Store(false)
		if err := d.readState(d.ctx, wire.TypePresetDirty); err != nil && d.ctx.Err() == nil {
			d.log.Warn("quadcortex: reading the unsaved-changes flag failed", "err", err)
		}
	}()
}

func (d *Device) lockOp(ctx context.Context) error {
	if err := d.Err(); err != nil {
		return err
	}
	select {
	case d.opSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.done:
		return d.Err()
	}
}

func (d *Device) unlockOp() { <-d.opSem }

func (d *Device) newID() uint64 {
	for {
		id := d.nextID.Add(1) - 1
		if id != 0 {
			return id
		}
	}
}

// origin attributes a device message (protocol.md 5.2).
func (d *Device) origin(rid uint64) Origin {
	switch {
	case rid == 0:
		return OriginUnit
	case rid >= d.idBase && rid < d.nextID.Load():
		return OriginClient
	default:
		return OriginOtherHost
	}
}

// reply matches a device message of type t carrying request ID rid.
func reply(t wire.Type, rid uint64) func(*inbound) bool {
	return func(in *inbound) bool { return in.typ == t && in.rid == rid }
}

// readReply matches the answer to a READ. A READ with a request ID takes
// the reply carrying it, or failing that, like a READ without one, the next
// state report (UPDATE) of that type without a request ID (protocol.md 5.2).
func readReply(t wire.Type, rid uint64) func(*inbound) bool {
	return func(in *inbound) bool {
		if in.typ != t {
			return false
		}
		return (rid != 0 && in.rid == rid) || (in.rid == 0 && in.action == pb.MessageAction_UPDATE)
	}
}

// identityReply matches the device's identity: a Version UPDATE that names
// the release or device type. On hardware it carried no request ID even when
// the READ did.
func identityReply(in *inbound) bool {
	v, ok := in.msg.(*pb.VersionMessage)
	return ok && in.action == pb.MessageAction_UPDATE && (v.ZenosGitHash != nil || v.DeviceType != nil)
}

// versionRequest matches the device's Version READ asking for the host's
// version (protocol.md 7.1).
func versionRequest(in *inbound) bool {
	return in.typ == wire.TypeVersion && in.action == pb.MessageAction_READ
}

// readID returns the request ID for a READ: none by default.
func (d *Device) readID() uint64 {
	if d.cfg.readIDs {
		return d.newID()
	}
	return 0
}

// readRequest builds a READ, with request ID rid unless it is 0.
func readRequest(t wire.Type, rid uint64) proto.Message {
	m, err := wire.NewMessage(t)
	if err != nil {
		panic(err) // only called with registered types
	}
	wire.SetAction(m, pb.MessageAction_READ)
	if rid != 0 {
		wire.SetRequestID(m, rid)
	}
	return m
}

func (d *Device) expect(match func(*inbound) bool, read bool) *call {
	c := &call{match: match, read: read, done: make(chan *inbound, 1)}
	d.mu.Lock()
	d.calls = append(d.calls, c)
	d.mu.Unlock()
	return c
}

func (d *Device) cancelCall(c *call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, x := range d.calls {
		if x == c {
			d.calls = append(d.calls[:i], d.calls[i+1:]...)
			return
		}
	}
}

// wait waits for c's message, the timeout, ctx or the end of the session.
func (d *Device) wait(ctx context.Context, c *call, timeout time.Duration) (*inbound, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case in := <-c.done:
		return in, nil
	case <-timer.C:
		d.cancelCall(c)
		select { // it may have arrived just now
		case in := <-c.done:
			return in, nil
		default:
		}
		return nil, fmt.Errorf("%w within %v", ErrTimeout, timeout)
	case <-ctx.Done():
		d.cancelCall(c)
		return nil, ctx.Err()
	case <-d.done:
		d.cancelCall(c)
		return nil, d.Err()
	}
}

// send writes m as one frame. sent reports whether any report was handed to
// the transport, i.e. whether the device may have received the message.
// A transport failure ends the session.
func (d *Device) send(ctx context.Context, m proto.Message) (sent bool, err error) {
	t, _ := wire.TypeOf(m)
	reports, err := wire.Encode(m)
	if err != nil {
		return false, err
	}
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if err := d.Err(); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if t != wire.TypeKeepAlive {
		d.log.Debug("quadcortex: send", "msg", wire.Summary(t, m))
	}
	for _, r := range reports {
		if err := d.t.WriteReport(ctx, r); err != nil {
			if ctx.Err() == nil && d.ctx.Err() == nil {
				d.fail(fmt.Errorf("write: %w", err))
				return true, fmt.Errorf("%w: write: %w", ErrDisconnected, err)
			}
			return true, err
		}
	}
	return true, nil
}

// sendBestEffort sends m without waiting, ignoring errors.
func (d *Device) sendBestEffort(m proto.Message) {
	ctx, cancel := context.WithTimeout(context.Background(), d.cfg.timing.reply)
	defer cancel()
	_, _ = d.send(ctx, m)
}

func (d *Device) touch() { d.lastRx.Store(time.Now().UnixNano()) }

func (d *Device) idle() time.Duration {
	return time.Since(time.Unix(0, d.lastRx.Load()))
}

// readLoop owns the transport's read side: it reassembles frames, decodes
// them and dispatches the messages.
func (d *Device) readLoop() {
	defer d.wg.Done()
	ra := wire.NewReassembler(wire.DeviceReportID, 0)
	for {
		r, err := d.t.ReadReport(d.ctx)
		if err != nil {
			if d.ctx.Err() == nil {
				d.fail(fmt.Errorf("read: %w", err))
			}
			return
		}
		d.touch()
		data, err := ra.Add(r)
		if err != nil {
			d.log.Debug("quadcortex: report dropped", "err", err)
			continue
		}
		if data == nil {
			continue
		}
		f, err := wire.ParseFrame(data)
		if err != nil {
			d.log.Debug("quadcortex: frame dropped", "err", err)
			continue
		}
		m, err := wire.Decode(f)
		if err != nil {
			d.log.Debug("quadcortex: frame skipped", "type", f.Type, "err", err)
			continue
		}
		in := &inbound{typ: f.Type, msg: m}
		in.rid, _ = wire.RequestID(m)
		in.action, _ = wire.Action(m)
		if d.log.Enabled(context.Background(), slog.LevelDebug) && !noisy(f.Type) {
			d.log.Debug("quadcortex: recv", "msg", wire.Summary(f.Type, m))
		}
		d.dispatch(in)
	}
}

// noisy reports types that arrive continuously and aren't worth logging.
func noisy(t wire.Type) bool {
	return t == wire.TypeGlobalTempo || t == wire.TypeCPULoad || t == wire.TypeIOMeter
}

// dispatch applies a message to the state, publishes the resulting events
// and wakes the calls waiting for it, in that order: when an operation
// returns, the state already shows its acknowledgement.
func (d *Device) dispatch(in *inbound) {
	d.mu.Lock()
	var matched []*call
	readReply := false
	kept := d.calls[:0]
	for _, c := range d.calls {
		if c.match(in) {
			matched = append(matched, c)
			readReply = readReply || c.read
		} else {
			kept = append(kept, c)
		}
	}
	clear(d.calls[len(kept):])
	d.calls = kept

	if v, ok := in.msg.(*pb.VersionMessage); ok && in.action == pb.MessageAction_UPDATE && (v.ZenosGitHash != nil || v.DeviceType != nil) {
		d.identity = Identity{Release: v.GetZenosGitHash(), DeviceType: v.GetDeviceType().String(), Name: v.GetCustomName()}
	}
	if m, ok := in.msg.(*pb.ResetCommsBuffersMessage); ok && len(matched) == 0 {
		d.log.Warn("quadcortex: the device's comms buffers were reset by someone else", "session", m.GetSessionId())
	}

	origin := d.origin(in.rid)
	if readReply {
		origin = OriginClient // learnt by reading; who made the change is unknown
	}
	events, ok := d.state.apply(in.msg, applyInfo{origin: origin, readReply: readReply})
	for _, ev := range events {
		for s := range d.subs {
			s.push(ev, false)
		}
	}
	d.mu.Unlock()

	if !ok {
		d.log.Warn("quadcortex: push not applied in full; re-reading state", "msg", wire.Summary(in.typ, in.msg))
		d.scheduleRefresh()
	} else if in.typ == wire.TypeRecallPreset && in.action == pb.MessageAction_UPDATE {
		d.refreshDue.Store(false) // the whole live preset is newer than what was due
	}
	if in.typ == wire.TypeSetlistPosition && in.action == pb.MessageAction_UPDATE && !readReply {
		// A preset was loaded. A recall made on the unit isn't followed by
		// a PresetDirty push (protocol.md 8.1), so ask.
		d.scheduleDirtyRead()
	}
	for _, c := range matched {
		c.done <- in
	}
}

// keepAliveLoop sends KeepAlive every second (protocol.md 6.4) and watches
// for a device that went silent.
func (d *Device) keepAliveLoop() {
	defer d.wg.Done()
	tick := time.NewTicker(d.cfg.timing.keepAlive)
	defer tick.Stop()
	var probed time.Time
	for {
		d.sendBestEffort(&pb.KeepAliveMessage{Action: pb.MessageAction_UPDATE, RequestId: proto.Uint64(0)})
		select {
		case <-d.ctx.Done():
			return
		case <-tick.C:
		}
		idle := d.idle()
		switch {
		case idle >= d.cfg.timing.idleDead:
			d.fail(fmt.Errorf("no reports from the device for %v", idle.Round(time.Second)))
			return
		case d.ready.Load() && idle >= d.cfg.timing.idleProbe && time.Since(probed) >= d.cfg.timing.idleProbe:
			// A READ the device answers quickly; the reply proves it's alive.
			// Never during Connect: its steps must not be interleaved.
			probed = time.Now()
			d.sendBestEffort(readRequest(wire.TypePresetDirty, d.readID()))
		}
	}
}

// fail ends the session because the device was lost.
func (d *Device) fail(cause error) {
	d.end(fmt.Errorf("%w: %w", ErrDisconnected, cause))
	d.mu.Lock()
	owns := d.owns
	d.mu.Unlock()
	if owns {
		d.closeTransport()
	}
}

// end records why the session ended, stops its goroutines and delivers
// Disconnected. It doesn't wait for the goroutines; it may run on one.
func (d *Device) end(err error) {
	d.endOnce.Do(func() {
		d.mu.Lock()
		d.err = err
		subs := d.subs
		d.subs = nil
		d.mu.Unlock()
		d.cancel()
		close(d.done)
		if !errors.Is(err, ErrClosed) {
			d.log.Warn("quadcortex: session ended", "err", err)
		}
		for s := range subs {
			s.push(Disconnected{Err: err}, true)
		}
	})
}

func (d *Device) closeTransport() {
	d.tOnce.Do(func() { d.tErr = d.t.Close() })
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// sleep waits for the duration, ctx or the end of the session.
func (d *Device) sleep(ctx context.Context, dur time.Duration) error {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.done:
		return d.Err()
	}
}
