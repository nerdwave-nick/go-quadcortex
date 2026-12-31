package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fixture"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// packet is one captured usbmon event.
type packet struct {
	at   time.Duration
	data []byte // usbmon header and data
}

type usbmonOpts struct {
	order   binary.ByteOrder
	mmapped bool
}

func (u usbmonOpts) event(kind, xfer, ep, dev byte, bus uint16, setup *[8]byte, status int32, data []byte) []byte {
	hdr := 48
	if u.mmapped {
		hdr = 64
	}
	b := make([]byte, hdr+len(data))
	u.order.PutUint64(b[0:], 0xffff8880deadbeef)
	b[8], b[9], b[10], b[11] = kind, xfer, ep, dev
	u.order.PutUint16(b[12:], bus)
	b[14] = '-'
	if setup != nil {
		b[14] = 0
		copy(b[40:48], setup[:])
	}
	b[15] = '<'
	if data != nil {
		b[15] = 0
	}
	u.order.PutUint32(b[28:], uint32(status))
	u.order.PutUint32(b[32:], uint32(len(data)))
	u.order.PutUint32(b[36:], uint32(len(data)))
	copy(b[hdr:], data)
	return b
}

const (
	qcBus = 3
	qcDev = 7
)

// scenario builds the usbmon events of a short session from the fixtures,
// with noise from other transfers and another device.
func scenario(t *testing.T, u usbmonOpts) []packet {
	t.Helper()
	var pkts []packet
	at := time.Duration(0)
	add := func(b []byte) {
		pkts = append(pkts, packet{at, b})
		at += time.Millisecond
	}
	host := func(r []byte) {
		add(u.event('S', xferControl, 0x00, qcDev, qcBus, &setReport, -115, r))
		add(u.event('C', xferControl, 0x00, qcDev, qcBus, nil, -32, nil)) // EPIPE
	}
	dev := func(r []byte) {
		add(u.event('S', xferInterrupt, 0x81, qcDev, qcBus, nil, -115, nil))
		add(u.event('C', xferInterrupt, 0x81, qcDev, qcBus, nil, 0, r))
	}
	load := func(name string) [][]byte { return fixture.MustLoad(name).Reports }

	// Noise first: a descriptor request and another device's bulk data.
	add(u.event('S', xferControl, 0x80, qcDev, qcBus, &[8]byte{0x80, 0x06, 0, 1, 0, 0, 18, 0}, -115, nil))
	add(u.event('C', 3, 0x82, 2, 1, nil, 0, bytes.Repeat([]byte{1}, 129)))
	add([]byte{1, 2, 3}) // truncated usbmon packet

	for _, r := range load("reset-comms-request") {
		host(r)
	}
	for _, r := range load("reset-comms-reply") {
		dev(r)
	}
	// Interleaved multi-report frames.
	h, d := load("grid-model-params-multireport"), load("cpuload-reply-multireport")
	host(h[0])
	dev(d[0])
	host(h[1])
	host(h[2])
	dev(d[1])
	host(h[3])
	for _, r := range load("recallpreset-gzip-reencoded") {
		dev(r)
	}
	for _, r := range load("license-encrypted-reencoded") {
		host(r)
	}
	// A device identity with fields that must be redacted.
	id := &pb.VersionMessage{Action: pb.MessageAction_UPDATE, ZenosGitHash: proto.String("4.2.0"),
		DeviceSerialNumber: proto.String("SERIAL-123"), MacAddress: proto.String("aa:bb:cc:dd:ee:ff")}
	b, _ := wire.Marshal(id)
	for _, r := range (wire.Frame{Type: wire.TypeVersion, Payload: b}).Reports(wire.DeviceReportID) {
		dev(r)
	}
	// The same protocol from a second unit on another bus.
	add(u.event('C', xferInterrupt, 0x81, 9, 4, nil, 0, load("unit-scene-push")[0]))
	return pkts
}

func pcapFile(order binary.ByteOrder, nano bool, link uint32, pkts []packet) []byte {
	var buf bytes.Buffer
	magic := uint32(0xa1b2c3d4)
	if nano {
		magic = 0xa1b23c4d
	}
	h := make([]byte, 24)
	order.PutUint32(h[0:], magic)
	order.PutUint16(h[4:], 2)
	order.PutUint16(h[6:], 4)
	order.PutUint32(h[16:], 262144)
	order.PutUint32(h[20:], link)
	buf.Write(h)
	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for _, p := range pkts {
		ts := base.Add(p.at)
		r := make([]byte, 16)
		order.PutUint32(r[0:], uint32(ts.Unix()))
		frac := uint32(ts.Nanosecond() / 1000)
		if nano {
			frac = uint32(ts.Nanosecond())
		}
		order.PutUint32(r[4:], frac)
		order.PutUint32(r[8:], uint32(len(p.data)))
		order.PutUint32(r[12:], uint32(len(p.data)))
		buf.Write(r)
		buf.Write(p.data)
	}
	return buf.Bytes()
}

// byteOrder can both put and append.
type byteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

func pcapngBlock(order byteOrder, typ uint32, body []byte) []byte {
	for len(body)%4 != 0 {
		body = append(body, 0)
	}
	b := make([]byte, 8, 12+len(body))
	order.PutUint32(b[0:], typ)
	order.PutUint32(b[4:], uint32(12+len(body)))
	b = append(b, body...)
	return order.AppendUint32(b, uint32(12+len(body)))
}

func pcapngFile(order byteOrder, link uint16, tsresol byte, pkts []packet) []byte {
	var buf bytes.Buffer
	shb := order.AppendUint32(nil, 0x1a2b3c4d)
	shb = order.AppendUint16(shb, 1)
	shb = order.AppendUint16(shb, 0)
	shb = order.AppendUint64(shb, 0xffffffffffffffff)
	buf.Write(pcapngBlock(order, blockSHB, shb))
	// An interface of another link type first, then the usbmon one.
	other := order.AppendUint16(nil, 1)
	other = order.AppendUint16(other, 0)
	other = order.AppendUint32(other, 65535)
	buf.Write(pcapngBlock(order, blockIDB, other))
	idb := order.AppendUint16(nil, link)
	idb = order.AppendUint16(idb, 0)
	idb = order.AppendUint32(idb, 262144)
	idb = order.AppendUint16(idb, 9) // if_tsresol
	idb = order.AppendUint16(idb, 1)
	idb = append(idb, tsresol, 0, 0, 0)
	idb = order.AppendUint16(idb, 0) // opt_endofopt
	idb = order.AppendUint16(idb, 0)
	buf.Write(pcapngBlock(order, blockIDB, idb))
	buf.Write(pcapngBlock(order, 4, []byte("name resolution, skipped")))
	buf.Write(pcapngBlock(order, blockEPB, append(order.AppendUint32(make([]byte, 0, 20), 0), make([]byte, 16)...))) // empty packet on interface 0

	base := uint64(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC).UnixNano())
	perSecond := uint64(1)
	for range tsresol {
		perSecond *= 10
	}
	for _, p := range pkts {
		ts := (base + uint64(p.at)) / (1e9 / perSecond)
		epb := order.AppendUint32(nil, 1)
		epb = order.AppendUint32(epb, uint32(ts>>32))
		epb = order.AppendUint32(epb, uint32(ts))
		epb = order.AppendUint32(epb, uint32(len(p.data)))
		epb = order.AppendUint32(epb, uint32(len(p.data)))
		epb = append(epb, p.data...)
		buf.Write(pcapngBlock(order, blockEPB, epb))
	}
	return buf.Bytes()
}

var wantText = []string{
	"0.000 -> ResetCommsBuffers request_id=1 session_id:\"f7819ce50b4545658b4c25504afc402e\"",
	"0.003 <- ResetCommsBuffers session_id:\"f7819ce50b4545658b4c25504afc402e\"",
	"0.007 <- CPULoad UPDATE request_id=1 cpu_total_load:",
	"0.004 -> Grid UPDATE request_id=41 preset:{chains:{models:{hash:18",
	"<- RecallPreset UPDATE request_id=45 preset:{name:\"Example Preset\"",
	"-> License (encrypted, 2 bytes)",
	"<- Version UPDATE zenos_git_hash:\"4.2.0\" device_serial_number:\"<redacted>\" mac_address:\"<redacted>\"",
}

func checkText(t *testing.T, out, warn string, wantLines int) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != wantLines {
		t.Errorf("%d lines, want %d:\n%s", len(lines), wantLines, out)
	}
	for _, w := range wantText {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	for _, w := range []string{"[4 reports]", "[2 reports]", "[10 reports, gzip]"} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q", w)
		}
	}
	if strings.Contains(out, "SERIAL-123") {
		t.Errorf("serial number not redacted")
	}
	if !strings.Contains(warn, "several devices speak the protocol (3.7, 4.9)") && !strings.Contains(warn, "(4.9, 3.7)") {
		t.Errorf("no warning about two devices: %q", warn)
	}
}

func sniffBytes(t *testing.T, capture []byte, o options) (string, string) {
	t.Helper()
	var out, warn bytes.Buffer
	if err := sniff(bytes.NewReader(capture), o, &out, &warn); err != nil {
		t.Fatalf("sniff: %v\n%s", err, warn.String())
	}
	return out.String(), warn.String()
}

func TestPcap(t *testing.T) {
	for _, tc := range []struct {
		name    string
		order   binary.ByteOrder
		nano    bool
		mmapped bool
	}{
		{"le-usec-mmapped", binary.LittleEndian, false, true},
		{"le-nsec-legacy", binary.LittleEndian, true, false},
		{"be-usec-mmapped", binary.BigEndian, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := uint32(linkUSBLinux)
			if tc.mmapped {
				link = linkUSBLinuxMmapped
			}
			pkts := scenario(t, usbmonOpts{tc.order, tc.mmapped})
			out, warn := sniffBytes(t, pcapFile(tc.order, tc.nano, link, pkts), options{})
			checkText(t, out, warn, 8)
			if !strings.Contains(warn, "1 truncated usbmon packets") {
				t.Errorf("warnings: %q", warn)
			}
		})
	}
}

func TestPcapng(t *testing.T) {
	for _, tc := range []struct {
		name    string
		order   byteOrder
		tsresol byte
		mmapped bool
	}{
		{"le-usec-mmapped", binary.LittleEndian, 6, true},
		{"be-nsec-legacy", binary.BigEndian, 9, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := uint16(linkUSBLinux)
			if tc.mmapped {
				link = linkUSBLinuxMmapped
			}
			pkts := scenario(t, usbmonOpts{tc.order, tc.mmapped})
			out, warn := sniffBytes(t, pcapngFile(tc.order, link, tc.tsresol, pkts), options{})
			checkText(t, out, warn, 8)
			if !strings.Contains(warn, "skipped 1 packets of link type 1") {
				t.Errorf("warnings: %q", warn)
			}
		})
	}
}

func TestFilters(t *testing.T) {
	capture := pcapFile(binary.LittleEndian, false, linkUSBLinuxMmapped, scenario(t, usbmonOpts{binary.LittleEndian, true}))

	out, warn := sniffBytes(t, capture, options{device: "3.7"})
	if n := strings.Count(out, "\n"); n != 7 || strings.Contains(warn, "several devices") {
		t.Errorf("-device 3.7: %d lines, warn %q", n, warn)
	}
	out, _ = sniffBytes(t, capture, options{only: typeSet("Grid, CPULoadMessage")})
	if n := strings.Count(out, "\n"); n != 2 || !strings.Contains(out, "Grid UPDATE") || !strings.Contains(out, "CPULoad UPDATE") {
		t.Errorf("-types: %q", out)
	}
	out, _ = sniffBytes(t, capture, options{skip: typeSet("ResetCommsBuffers,License")})
	if strings.Contains(out, "ResetCommsBuffers") || strings.Contains(out, "License") {
		t.Errorf("-skip: %q", out)
	}
	out, _ = sniffBytes(t, capture, options{raw: true})
	if !strings.Contains(out, "SERIAL-123") {
		t.Errorf("-raw redacted the serial number")
	}
	out, _ = sniffBytes(t, capture, options{hex: true, only: typeSet("Scene")})
	if !strings.Contains(out, "payload 08011806") {
		t.Errorf("-hex: %q", out)
	}
}

func TestJSON(t *testing.T) {
	capture := pcapFile(binary.LittleEndian, false, linkUSBLinuxMmapped, scenario(t, usbmonOpts{binary.LittleEndian, true}))
	out, _ := sniffBytes(t, capture, options{json: true, hex: true})
	var frames []frameJSON
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var f frameJSON
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatalf("bad JSON %q: %v", line, err)
		}
		frames = append(frames, f)
	}
	if len(frames) != 8 {
		t.Fatalf("%d frames", len(frames))
	}
	f := frames[0]
	if f.Type != "ResetCommsBuffers" || f.TypeID != 52 || f.Direction != "host_to_device" || f.Device != "3.7" ||
		f.RequestID == nil || *f.RequestID != 1 || f.Reports != 1 || f.Payload == "" {
		t.Errorf("first frame = %+v", f)
	}
	var msg map[string]any
	if err := json.Unmarshal(f.Message, &msg); err != nil || msg["session_id"] != "f7819ce50b4545658b4c25504afc402e" {
		t.Errorf("message = %s (%v)", f.Message, err)
	}
	for _, f := range frames {
		if f.Type == "License" && (!f.Encrypted || f.Error == "" || f.Message != nil) {
			t.Errorf("encrypted frame = %+v", f)
		}
		if f.Type == "RecallPreset" && (!f.Gzip || f.Reports != 10) {
			t.Errorf("gzip frame = %+v", f)
		}
	}
}

func TestBadInput(t *testing.T) {
	var out, warn bytes.Buffer
	for name, in := range map[string][]byte{
		"empty":       nil,
		"garbage":     []byte("this is not a capture file at all"),
		"short pcap":  pcapFile(binary.LittleEndian, false, linkUSBLinuxMmapped, nil)[:10],
		"cut record":  pcapFile(binary.LittleEndian, false, linkUSBLinuxMmapped, []packet{{0, make([]byte, 100)}})[:24+16+50],
		"pcapng junk": append(pcapngBlock(binary.LittleEndian, blockSHB, []byte{1, 2, 3, 4, 0, 0, 0, 0}), 0),
	} {
		if err := sniff(bytes.NewReader(in), options{}, &out, &warn); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := sniff(bytes.NewReader(nil), options{device: "x"}, &out, &warn); err == nil {
		t.Errorf("bad -device accepted")
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "capture.pcap")
	if err := os.WriteFile(path, pcapFile(binary.LittleEndian, false, linkUSBLinuxMmapped, scenario(t, usbmonOpts{binary.LittleEndian, true})), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"-device", "3.7", path}, &out, &errOut); code != 0 || strings.Count(out.String(), "\n") != 7 {
		t.Errorf("exit %d\n%s\n%s", code, out.String(), errOut.String())
	}
	if code := run([]string{}, &out, &errOut); code != 2 {
		t.Errorf("no args: exit %d", code)
	}
	if code := run([]string{filepath.Join(dir, "missing.pcap")}, &out, &errOut); code != 1 {
		t.Errorf("missing file: exit %d", code)
	}
}
