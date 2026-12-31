package wire_test

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fixture"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

func reportID(f *fixture.Fixture) byte {
	if f.Direction == fixture.HostToDevice {
		return wire.HostReportID
	}
	return wire.DeviceReportID
}

// TestFixtures reassembles, decodes and re-encodes every fixture.
func TestFixtures(t *testing.T) {
	all, err := fixture.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 29 {
		t.Fatalf("loaded %d fixtures, want 29", len(all))
	}
	for _, fx := range all {
		t.Run(fx.Name, func(t *testing.T) {
			id := reportID(fx)
			ra := wire.NewReassembler(id, 0)
			var data []byte
			for i, r := range fx.Reports {
				got, err := ra.Add(r)
				if err != nil {
					t.Fatalf("report %d: %v", i, err)
				}
				if (got != nil) != (i == len(fx.Reports)-1) {
					t.Fatalf("report %d: frame complete = %v", i, got != nil)
				}
				data = got
			}
			f, err := wire.ParseFrame(data)
			if err != nil {
				t.Fatal(err)
			}

			// Trailer and payload as recorded.
			if uint32(f.Type) != fx.Trailer.MessageType || f.Encrypted != fx.Trailer.Encrypted || f.Gzip != fx.Trailer.Gzip {
				t.Errorf("trailer = %v enc=%v gzip=%v, want %d enc=%v gzip=%v",
					f.Type, f.Encrypted, f.Gzip, fx.Trailer.MessageType, fx.Trailer.Encrypted, fx.Trailer.Gzip)
			}
			if got := hex.EncodeToString(f.Opaque[:]); got != fx.Trailer.Opaque {
				t.Errorf("opaque = %s, want %s", got, fx.Trailer.Opaque)
			}
			if !bytes.Equal(f.Payload, fx.Payload) {
				t.Errorf("payload differs from payload_hex")
			}

			// Framing round trip: the same frame splits into the same reports,
			// byte for byte, padding included.
			if got := f.Reports(id); !equalReports(got, fx.Reports) {
				t.Errorf("re-split reports differ")
			}

			if fx.Trailer.Encrypted {
				if _, err := wire.Decode(f); !errors.Is(err, wire.ErrEncrypted) {
					t.Errorf("Decode encrypted frame: err = %v, want ErrEncrypted", err)
				}
				return
			}
			m, err := wire.Decode(f)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(m.ProtoReflect().Descriptor().FullName()); got != fx.Trailer.Message {
				t.Errorf("decoded %s, want %s", got, fx.Trailer.Message)
			}
			if !fx.Truncated() {
				want := m.ProtoReflect().New().Interface()
				if err := prototext.Unmarshal([]byte(fx.MessageText), want); err != nil {
					t.Fatalf("message_text: %v", err)
				}
				if !proto.Equal(m, want) {
					t.Errorf("decoded message differs from message_text\n got: %v\nwant: %v", m, want)
				}
			}

			// Message round trip: the host's encoding is deterministic, so
			// re-marshalling reproduces the payload exactly (inflated, for gzip
			// frames, whose compressor output isn't canonical).
			plain, err := f.Plain()
			if err != nil {
				t.Fatal(err)
			}
			b, err := wire.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(b, plain) {
				t.Errorf("re-marshalled payload differs:\n got %x\nwant %x", b, plain)
			}

			// Host frames re-encode to the captured reports.
			if fx.Direction == fixture.HostToDevice {
				reports, err := wire.Encode(m)
				if err != nil {
					t.Fatal(err)
				}
				if !equalReports(reports, fx.Reports) {
					t.Errorf("Encode differs from captured reports")
				}
			}
		})
	}
}

func equalReports(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func TestRegistryCoversEveryNamedType(t *testing.T) {
	for n := wire.Type(1); n <= 72; n++ {
		m, err := wire.NewMessage(n)
		if err != nil {
			t.Fatalf("type %d: %v", n, err)
		}
		want := "cortex_protobuf_v2." + n.String() + "Message"
		if got := string(m.ProtoReflect().Descriptor().FullName()); got != want {
			t.Errorf("type %d: %s, want %s", n, got, want)
		}
		if back, ok := wire.TypeOf(m); !ok || back != n {
			t.Errorf("TypeOf(%s) = %v, %v", want, back, ok)
		}
	}
	for _, n := range []wire.Type{0, 73, 1000} {
		if _, err := wire.NewMessage(n); !errors.Is(err, wire.ErrUnknownType) {
			t.Errorf("type %d: err = %v, want ErrUnknownType", n, err)
		}
		if _, err := wire.Decode(wire.Frame{Type: n}); !errors.Is(err, wire.ErrUnknownType) {
			t.Errorf("Decode type %d: err = %v, want ErrUnknownType", n, err)
		}
	}
	if got := wire.Type(73).String(); got != "Type(73)" {
		t.Errorf("Type(73).String() = %q", got)
	}
}

func TestSplitSizes(t *testing.T) {
	for _, tc := range []struct {
		size  int
		flags []byte
		lens  []int
	}{
		{0, []byte{0xc0}, []int{0}},
		{8, []byte{0xc0}, []int{8}},
		{126, []byte{0xc0}, []int{126}},
		{127, []byte{0x40, 0x80}, []int{126, 1}},
		{252, []byte{0x40, 0x80}, []int{126, 126}},
		{300, []byte{0x40, 0x00, 0x80}, []int{126, 126, 48}},
	} {
		data := bytes.Repeat([]byte{0xab}, tc.size)
		reports := wire.Split(wire.HostReportID, data)
		if len(reports) != len(tc.flags) {
			t.Fatalf("size %d: %d reports, want %d", tc.size, len(reports), len(tc.flags))
		}
		ra := wire.NewReassembler(wire.HostReportID, 0)
		var got []byte
		for i, r := range reports {
			if len(r) != wire.ReportSize || r[0] != wire.HostReportID || r[2] != tc.flags[i] || int(r[1]) != tc.lens[i] {
				t.Errorf("size %d report %d: header % x", tc.size, i, r[:3])
			}
			for _, p := range r[3+int(r[1]):] {
				if p != 0 {
					t.Fatalf("size %d report %d: nonzero padding", tc.size, i)
				}
			}
			var err error
			if got, err = ra.Add(r); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(got, data) {
			t.Errorf("size %d: reassembled data differs", tc.size)
		}
	}
}

func report(id, n, flags byte, fill byte) []byte {
	r := make([]byte, wire.ReportSize)
	r[0], r[1], r[2] = id, n, flags
	for i := 3; i < 3+int(n) && i < len(r); i++ {
		r[i] = fill
	}
	return r
}

func TestReassemblerRejects(t *testing.T) {
	ra := wire.NewReassembler(wire.DeviceReportID, 300)

	if _, err := ra.Add(make([]byte, 64)); !errors.Is(err, wire.ErrReportSize) {
		t.Errorf("short report: %v", err)
	}
	if _, err := ra.Add(report(wire.HostReportID, 8, 0xc0, 1)); !errors.Is(err, wire.ErrReportID) {
		t.Errorf("wrong ID: %v", err)
	}
	if _, err := ra.Add(report(wire.DeviceReportID, 127, 0xc0, 1)); !errors.Is(err, wire.ErrDataLength) {
		t.Errorf("L=127: %v", err)
	}
	if _, err := ra.Add(report(wire.DeviceReportID, 126, 0x00, 1)); !errors.Is(err, wire.ErrOrphan) {
		t.Errorf("continuation without FIRST: %v", err)
	}
	if _, err := ra.Add(report(wire.DeviceReportID, 10, 0x80, 1)); !errors.Is(err, wire.ErrOrphan) {
		t.Errorf("LAST without FIRST: %v", err)
	}

	// A bad length in the middle of a frame drops the frame; the following
	// continuation is then an orphan.
	if got, err := ra.Add(report(wire.DeviceReportID, 126, 0x40, 1)); got != nil || err != nil {
		t.Fatalf("FIRST: %v %v", got, err)
	}
	if _, err := ra.Add(report(wire.DeviceReportID, 200, 0x00, 1)); !errors.Is(err, wire.ErrDataLength) {
		t.Errorf("bad length mid-frame: %v", err)
	}
	if _, err := ra.Add(report(wire.DeviceReportID, 10, 0x80, 1)); !errors.Is(err, wire.ErrOrphan) {
		t.Errorf("LAST after dropped frame: %v", err)
	}

	// Frames above the limit are dropped.
	ra.Add(report(wire.DeviceReportID, 126, 0x40, 1))
	ra.Add(report(wire.DeviceReportID, 126, 0x00, 1))
	if _, err := ra.Add(report(wire.DeviceReportID, 126, 0x00, 1)); !errors.Is(err, wire.ErrFrameTooLarge) {
		t.Errorf("oversized frame: %v", err)
	}
}

func TestReassemblerFirstRestarts(t *testing.T) {
	ra := wire.NewReassembler(wire.DeviceReportID, 0)
	ra.Add(report(wire.DeviceReportID, 126, 0x40, 1))
	ra.Add(report(wire.DeviceReportID, 126, 0x00, 1))
	// A new FIRST discards the incomplete frame.
	got, err := ra.Add(report(wire.DeviceReportID, 9, 0xc0, 2))
	if err != nil || !bytes.Equal(got, bytes.Repeat([]byte{2}, 9)) {
		t.Fatalf("got %x, %v", got, err)
	}
	if ra.Abandoned != 1 {
		t.Errorf("Abandoned = %d, want 1", ra.Abandoned)
	}
}

// TestInterleavedDirections feeds reports of both directions, interleaved, to
// one reassembler per direction, as a sniffer does.
func TestInterleavedDirections(t *testing.T) {
	host := fixture.MustLoad("grid-model-params-multireport")
	dev := fixture.MustLoad("cpuload-reply-multireport")
	hr := wire.NewReassembler(wire.HostReportID, 0)
	dr := wire.NewReassembler(wire.DeviceReportID, 0)
	feed := func(r []byte) []byte {
		ra := hr
		if r[0] == wire.DeviceReportID {
			ra = dr
		}
		got, err := ra.Add(r)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	var frames [][]byte
	order := [][]byte{host.Reports[0], dev.Reports[0], host.Reports[1], host.Reports[2], dev.Reports[1], host.Reports[3]}
	for _, r := range order {
		if f := feed(r); f != nil {
			frames = append(frames, f)
		}
	}
	if len(frames) != 2 {
		t.Fatalf("%d frames, want 2", len(frames))
	}
	for i, want := range [][]byte{dev.Payload, host.Payload} {
		f, _ := wire.ParseFrame(frames[i])
		if !bytes.Equal(f.Payload, want) {
			t.Errorf("frame %d payload differs", i)
		}
	}
}

func TestDecodeGzipAndCorrupt(t *testing.T) {
	m := &pb.SceneMessage{Action: pb.MessageAction_UPDATE, SelectedScene: proto.Uint32(3)}
	plain, _ := wire.Marshal(m)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(plain)
	zw.Close()
	got, err := wire.Decode(wire.Frame{Type: wire.TypeScene, Gzip: true, Payload: buf.Bytes()})
	if err != nil || !proto.Equal(got, m) {
		t.Fatalf("gzip decode: %v %v", got, err)
	}
	if _, err := wire.Decode(wire.Frame{Type: wire.TypeScene, Gzip: true, Payload: []byte{1, 2, 3}}); !errors.Is(err, wire.ErrInflate) {
		t.Errorf("bad gzip: %v", err)
	}
	if _, err := wire.Decode(wire.Frame{Type: wire.TypeScene, Payload: []byte{0xff, 0xff}}); err == nil {
		t.Errorf("bad protobuf: no error")
	}
}

func TestRequestIDAndAction(t *testing.T) {
	ka := &pb.KeepAliveMessage{Action: pb.MessageAction_UPDATE, RequestId: proto.Uint64(0)}
	if id, ok := wire.RequestID(ka); !ok || id != 0 {
		t.Errorf("explicit 0: %d %v", id, ok)
	}
	if _, ok := wire.RequestID(&pb.PresetDirtyMessage{}); ok {
		t.Errorf("absent request_id reported present")
	}
	if _, ok := wire.Action(&pb.ConnectionMessage{}); ok {
		t.Errorf("ConnectionMessage has no action")
	}
	m := &pb.SceneMessage{}
	wire.SetAction(m, pb.MessageAction_READ)
	wire.SetRequestID(m, 7)
	if a, _ := wire.Action(m); a != pb.MessageAction_READ || m.GetRequestId() != 7 {
		t.Errorf("SetAction/SetRequestID: %v", m)
	}
}

func TestRedactAndSummary(t *testing.T) {
	v := &pb.VersionMessage{
		Action:             pb.MessageAction_UPDATE,
		ZenosGitHash:       proto.String("4.2.0"),
		DeviceSerialNumber: proto.String("SERIAL-PLACEHOLDER"),
		MacAddress:         proto.String("00:00:00:00:00:00"),
	}
	s := wire.Summary(wire.TypeVersion, v)
	if strings.Contains(s, "SERIAL-PLACEHOLDER") || strings.Contains(s, "00:00:00") {
		t.Errorf("Summary leaks identifying fields: %s", s)
	}
	if !strings.HasPrefix(s, "Version UPDATE ") || !strings.Contains(s, `"4.2.0"`) {
		t.Errorf("Summary = %s", s)
	}
	if v.GetDeviceSerialNumber() != "SERIAL-PLACEHOLDER" {
		t.Errorf("Redact modified its input")
	}
	sc := &pb.SceneMessage{Action: pb.MessageAction_UPDATE, RequestId: proto.Uint64(14), SelectedScene: proto.Uint32(6)}
	if got := wire.Summary(wire.TypeScene, sc); got != "Scene UPDATE request_id=14 selected_scene:6" {
		t.Errorf("Summary = %q", got)
	}
}

// FuzzReassemble feeds arbitrary bytes, cut into reports, to a reassembler
// and decodes whatever frames come out. It must never panic.
func FuzzReassemble(f *testing.F) {
	all, err := fixture.All()
	if err != nil {
		f.Fatal(err)
	}
	for _, fx := range all {
		f.Add(bytes.Join(fx.Reports, nil))
	}
	f.Add([]byte{})
	f.Add(report(wire.DeviceReportID, 255, 0xc0, 0))
	f.Fuzz(func(t *testing.T, data []byte) {
		ra := wire.NewReassembler(wire.DeviceReportID, 4096)
		for len(data) > 0 {
			n := min(len(data), wire.ReportSize)
			r := make([]byte, wire.ReportSize)
			copy(r, data[:n])
			// Mostly well-formed IDs, so the fuzzer explores the frame paths.
			if r[0]&1 == 1 {
				r[0] = wire.DeviceReportID
			}
			data = data[n:]
			frame, err := ra.Add(r)
			if err != nil || frame == nil {
				continue
			}
			fr, err := wire.ParseFrame(frame)
			if err != nil {
				continue
			}
			if m, err := wire.Decode(fr); err == nil {
				_ = wire.Summary(fr.Type, m)
			}
		}
	})
}
