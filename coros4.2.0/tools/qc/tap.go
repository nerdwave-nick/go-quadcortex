package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// Directions, as printed.
const (
	toDevice   = "->"
	fromDevice = "<-"
)

// frame is one decoded frame seen on the transport.
type frame struct {
	at   time.Time
	dir  string
	typ  wire.Type
	msg  proto.Message // nil if it couldn't be decoded
	err  error
	rid  uint64
	meta bool // KeepAlive or device noise (meters, metronome, CPU load)
}

// tap wraps a transport. It decodes every frame in both directions for the
// write report, and with trace set hex-dumps every report.
type tap struct {
	inner quadcortex.Transport
	trace io.Writer
	start time.Time

	mu     sync.Mutex
	host   *wire.Reassembler
	dev    *wire.Reassembler
	frames []frame
}

func newTap(t quadcortex.Transport, trace io.Writer) *tap {
	return &tap{
		inner: t,
		trace: trace,
		start: time.Now(),
		host:  wire.NewReassembler(wire.HostReportID, 0),
		dev:   wire.NewReassembler(wire.DeviceReportID, 0),
	}
}

func (t *tap) ReadReport(ctx context.Context) ([]byte, error) {
	r, err := t.inner.ReadReport(ctx)
	if err == nil {
		t.observe(fromDevice, r)
	}
	return r, err
}

func (t *tap) WriteReport(ctx context.Context, r []byte) error {
	t.observe(toDevice, r)
	return t.inner.WriteReport(ctx, r)
}

func (t *tap) Close() error { return t.inner.Close() }

func (t *tap) observe(dir string, r []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.trace != nil {
		fmt.Fprintf(t.trace, "%9.3f %s %s\n", now.Sub(t.start).Seconds(), dir, hexReport(r))
	}
	ra := t.dev
	if dir == toDevice {
		ra = t.host
	}
	data, err := ra.Add(r)
	if err != nil || data == nil {
		return
	}
	f, err := wire.ParseFrame(data)
	if err != nil {
		return
	}
	fr := frame{at: now, dir: dir, typ: f.Type}
	fr.msg, fr.err = wire.Decode(f)
	if fr.msg != nil {
		fr.rid, _ = wire.RequestID(fr.msg)
	}
	fr.meta = isMeta(fr)
	t.frames = append(t.frames, fr)
}

// isMeta reports frames that are not worth showing in a write report.
func isMeta(f frame) bool {
	switch f.typ {
	case wire.TypeKeepAlive, wire.TypeGlobalTempo, wire.TypeCPULoad, wire.TypeIOMeter:
		return true
	case wire.TypeGrid:
		if g, ok := f.msg.(*pb.GridMessage); ok && g.UpdateType != nil && g.GetUpdateType() == pb.GridMessage_METER_UPDATE {
			return true
		}
	}
	return f.msg == nil && f.err != nil
}

// mark returns a position in the frame log.
func (t *tap) mark() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.frames)
}

// since returns the frames logged after mark.
func (t *tap) since(mark int) []frame {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]frame(nil), t.frames[mark:]...)
}

// hexReport renders a report's header and data; the zero padding is
// summarised.
func hexReport(r []byte) string {
	n := len(r)
	if len(r) >= 3 && int(r[1]) <= len(r)-3 {
		n = 3 + int(r[1])
	}
	var sb strings.Builder
	for i, b := range r[:n] {
		if i > 0 {
			sb.WriteByte(' ')
		}
		fmt.Fprintf(&sb, "%02x", b)
	}
	if pad := len(r) - n; pad > 0 {
		fmt.Fprintf(&sb, " (+%d padding)", pad)
	}
	return sb.String()
}

// describe renders a frame for people.
func (f frame) describe(start time.Time) string {
	body := ""
	switch {
	case f.msg != nil:
		body = wire.Summary(f.typ, f.msg)
	case f.err != nil:
		body = fmt.Sprintf("%v (%v)", f.typ, f.err)
	}
	return fmt.Sprintf("+%.3fs %s", f.at.Sub(start).Seconds(), body)
}
