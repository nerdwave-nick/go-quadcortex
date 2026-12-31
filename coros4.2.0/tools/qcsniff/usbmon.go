package main

import (
	"bytes"
	"fmt"
	"time"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// usbEvent is one usbmon event (Linux Documentation/usb/usbmon.rst,
// struct usbmon_packet).
type usbEvent struct {
	kind     byte // 'S' submit, 'C' complete, 'E' error
	xfer     byte // 0 isochronous, 1 interrupt, 2 control, 3 bulk
	endpoint byte // number, with 0x80 for IN
	device   byte
	bus      uint16
	hasSetup bool
	setup    [8]byte
	status   int32
	data     []byte
}

// Transfer types.
const (
	xferInterrupt = 1
	xferControl   = 2
)

func parseUSBMon(rec record) (usbEvent, error) {
	hdr := 48
	if rec.link == linkUSBLinuxMmapped {
		hdr = 64
	}
	b := rec.data
	if len(b) < hdr {
		return usbEvent{}, fmt.Errorf("usbmon header truncated (%d bytes)", len(b))
	}
	o := rec.order
	ev := usbEvent{
		kind:     b[8],
		xfer:     b[9],
		endpoint: b[10],
		device:   b[11],
		bus:      o.Uint16(b[12:14]),
		hasSetup: b[14] == 0,
		status:   int32(o.Uint32(b[28:32])),
	}
	copy(ev.setup[:], b[40:48])
	lenCap := int(o.Uint32(b[36:40]))
	if b[15] == 0 { // data present
		ev.data = b[hdr:min(hdr+lenCap, len(b))]
	}
	return ev, nil
}

// setReport is the setup packet of the host's SET_REPORT to interface 5
// (protocol.md 2.3): bmRequestType 0x21, bRequest 0x09, wValue 0x0202,
// wIndex 5, wLength 129.
var setReport = [8]byte{0x21, 0x09, 0x02, 0x02, 0x05, 0x00, wire.ReportSize, 0x00}

// report extracts a HID report of the control protocol from an event:
// the data of a SET_REPORT submission (host to device), or of a completed
// interrupt IN transfer on endpoint 0x81 (device to host).
func (ev usbEvent) report() (dir string, r []byte, ok bool) {
	switch {
	case ev.kind == 'S' && ev.xfer == xferControl && ev.hasSetup && ev.setup == setReport && len(ev.data) == wire.ReportSize:
		return toDevice, ev.data, true
	case ev.kind == 'C' && ev.xfer == xferInterrupt && ev.endpoint == 0x81 && ev.status == 0 &&
		len(ev.data) == wire.ReportSize && ev.data[0] == wire.DeviceReportID:
		return fromDevice, ev.data, true
	}
	return "", nil, false
}

// deviceKey identifies a USB device in a capture.
type deviceKey struct {
	bus    uint16
	device byte
}

func (k deviceKey) String() string { return fmt.Sprintf("%d.%d", k.bus, k.device) }

func parseDeviceKey(s string) (deviceKey, error) {
	var k deviceKey
	var rest string
	if n, _ := fmt.Sscanf(s, "%d.%d%s", &k.bus, &k.device, &rest); n != 2 {
		return k, fmt.Errorf("device %q: want <bus>.<device>, e.g. 3.7", s)
	}
	return k, nil
}

// assembler rebuilds frames per device and direction.
type assembler struct {
	ra    *wire.Reassembler
	start time.Time // time of the frame's first report
	n     int       // reports in the current frame
}

func newAssembler(dir string) *assembler {
	id := wire.DeviceReportID
	if dir == toDevice {
		id = wire.HostReportID
	}
	return &assembler{ra: wire.NewReassembler(id, 0)}
}

// add feeds a report and returns a completed frame with its first report's
// time and its report count.
func (a *assembler) add(r []byte, ts time.Time) (frame []byte, start time.Time, reports int, err error) {
	if len(r) > 2 && r[2]&wire.FlagFirst != 0 {
		a.start, a.n = ts, 0
	}
	a.n++
	data, err := a.ra.Add(bytes.Clone(r))
	if err != nil || data == nil {
		return nil, time.Time{}, 0, err
	}
	return data, a.start, a.n, nil
}
