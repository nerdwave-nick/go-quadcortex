package fakeqc

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// ReadReport returns the next report the unit sends.
func (u *Unit) ReadReport(ctx context.Context) ([]byte, error) {
	for {
		u.mu.Lock()
		if len(u.queue) > 0 {
			r := u.queue[0]
			u.queue = u.queue[1:]
			u.mu.Unlock()
			return r, nil
		}
		u.mu.Unlock()
		select {
		case <-u.wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-u.closed:
			return nil, ErrClosed
		case <-u.unplugged:
			return nil, ErrUnplugged
		}
	}
}

// WriteReport accepts one host report.
func (u *Unit) WriteReport(ctx context.Context, report []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-u.closed:
		return ErrClosed
	case <-u.unplugged:
		return ErrUnplugged
	default:
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := checkReport(report); err != nil {
		return u.violation(err)
	}
	data, err := u.ra.Add(report)
	if err != nil {
		return u.violation(err)
	}
	if data == nil {
		return nil
	}
	f, err := wire.ParseFrame(data)
	if err != nil {
		return u.violation(err)
	}
	if f.Encrypted || f.Gzip || f.Opaque != [2]byte{} {
		return u.violation(fmt.Errorf("nonzero trailer bytes 4-7 % x", data[len(data)-4:]))
	}
	m, err := wire.Decode(f)
	if err != nil {
		return u.violation(err)
	}
	u.received = append(u.received, Message{Type: f.Type, Msg: m})
	u.handle(f.Type, m)
	return nil
}

// checkReport checks the host report layout of protocol.md 3.1.
func checkReport(r []byte) error {
	if len(r) != wire.ReportSize {
		return fmt.Errorf("report of %d bytes", len(r))
	}
	if r[0] != wire.HostReportID {
		return fmt.Errorf("report ID 0x%02x", r[0])
	}
	if r[2]&^(wire.FlagFirst|wire.FlagLast) != 0 {
		return fmt.Errorf("flags 0x%02x", r[2])
	}
	n := int(r[1])
	if n > wire.MaxReportData {
		return fmt.Errorf("data length %d", n)
	}
	if r[2]&wire.FlagLast == 0 && n != wire.MaxReportData {
		return fmt.Errorf("non-final report with %d data bytes", n)
	}
	if slices.ContainsFunc(r[3+n:], func(b byte) bool { return b != 0 }) {
		return fmt.Errorf("nonzero padding")
	}
	return nil
}

func (u *Unit) violation(err error) error {
	err = fmt.Errorf("fakeqc: host protocol violation: %w", err)
	if u.err == nil {
		u.err = err
	}
	return err
}

// Close closes the transport.
func (u *Unit) Close() error {
	u.closeOnce.Do(func() { close(u.closed) })
	return nil
}

// Closed reports whether Close was called.
func (u *Unit) Closed() bool {
	select {
	case <-u.closed:
		return true
	default:
		return false
	}
}

// Unplug simulates pulling the cable: reads and writes fail from now on.
func (u *Unit) Unplug() { u.plugOnce.Do(func() { close(u.unplugged) }) }

// Err returns the first protocol violation the host committed, if any.
func (u *Unit) Err() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.err
}

// Received returns the messages the host sent, in order.
func (u *Unit) Received() []Message {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.received)
}

// ReceivedTypes returns the types of the messages the host sent, in order,
// leaving out KeepAlive.
func (u *Unit) ReceivedTypes() []wire.Type {
	var out []wire.Type
	for _, m := range u.Received() {
		if m.Type != wire.TypeKeepAlive {
			out = append(out, m.Type)
		}
	}
	return out
}

// Set changes the unit's options.
func (u *Unit) Set(f func(*Options)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f(&u.opts)
}

// Push sends m as a device message.
func (u *Unit) Push(m proto.Message) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.send(m)
}

// PushFrame sends an arbitrary device frame.
func (u *Unit) PushFrame(f wire.Frame) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.enqueue(f.Reports(wire.DeviceReportID)...)
}

// PushReport sends one raw report.
func (u *Unit) PushReport(r []byte) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.enqueue(slices.Clone(r))
}

// send encodes m as a device frame. RecallPreset frames are gzip-compressed,
// as the device does. Callers hold u.mu.
func (u *Unit) send(m proto.Message) {
	t, ok := wire.TypeOf(m)
	if !ok {
		panic(fmt.Sprintf("fakeqc: unregistered message %T", m))
	}
	b, err := wire.Marshal(m)
	if err != nil {
		panic(err)
	}
	f := wire.Frame{Type: t, Payload: b}
	if t == wire.TypeRecallPreset {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		zw.Write(b)
		zw.Close()
		f.Payload, f.Gzip = buf.Bytes(), true
	}
	// Device trailer bytes 6-7 are arbitrary; vary them as the device does.
	u.opaque += 0x1d3
	binary.LittleEndian.PutUint16(f.Opaque[:], u.opaque)
	u.enqueue(f.Reports(wire.DeviceReportID)...)
}

func (u *Unit) enqueue(reports ...[]byte) {
	if u.opts.Silent {
		return
	}
	select {
	case <-u.closed:
		return
	default:
	}
	u.queue = append(u.queue, reports...)
	select {
	case u.wake <- struct{}{}:
	default:
	}
}
