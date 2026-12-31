// Command qcsniff decodes the Quad Cortex control protocol (CorOS 4.2.0) in a
// Linux usbmon capture: pcap or pcapng, link type 220 (usbmon, mmapped) or
// 189 (usbmon). It prints one line per frame, in either direction, decoded
// with the go-quadcortex wire package. It is meant for collecting evidence,
// e.g. when a new CorOS release appears.
//
// Usage:
//
//	qcsniff [flags] capture.pcapng
//
// Capture with Wireshark or with tcpdump on a usbmon interface
// (modprobe usbmon; tcpdump -i usbmonN -w capture.pcap). Captures contain
// the unit's serial number and the owner's presets; don't publish them.
package main

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// Directions, as printed.
const (
	toDevice   = "->"
	fromDevice = "<-"
)

type options struct {
	json   bool
	hex    bool
	raw    bool
	device string
	only   map[string]bool
	skip   map[string]bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("qcsniff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o options
	var only, skip string
	fs.BoolVar(&o.json, "json", false, "print JSON lines instead of text")
	fs.BoolVar(&o.hex, "hex", false, "include each frame's payload in hex")
	fs.BoolVar(&o.raw, "raw", false, "don't redact the serial number and MAC address")
	fs.StringVar(&o.device, "device", "", "only this USB device, as <bus>.<device> (default: every device that speaks the protocol)")
	fs.StringVar(&only, "types", "", "only these message types, comma-separated (e.g. Grid,Scene)")
	fs.StringVar(&skip, "skip", "", "leave out these message types, comma-separated (e.g. KeepAlive,GlobalTempo)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: qcsniff [flags] capture.pcap|capture.pcapng (- for stdin)")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	o.only, o.skip = typeSet(only), typeSet(skip)

	var in io.Reader = os.Stdin
	if name := fs.Arg(0); name != "-" {
		f, err := os.Open(name)
		if err != nil {
			fmt.Fprintf(stderr, "qcsniff: %v\n", err)
			return 1
		}
		defer f.Close()
		in = f
	}
	out := bufio.NewWriter(stdout)
	defer out.Flush()
	if err := sniff(in, o, out, stderr); err != nil {
		out.Flush()
		fmt.Fprintf(stderr, "qcsniff: %v\n", err)
		return 1
	}
	return 0
}

func typeSet(s string) map[string]bool {
	if s == "" {
		return nil
	}
	m := map[string]bool{}
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			m[strings.ToLower(strings.TrimSuffix(t, "Message"))] = true
		}
	}
	return m
}

// sniff decodes a capture.
func sniff(in io.Reader, o options, out, warn io.Writer) error {
	var want *deviceKey
	if o.device != "" {
		k, err := parseDeviceKey(o.device)
		if err != nil {
			return err
		}
		want = &k
	}
	cr, err := openCapture(in)
	if err != nil {
		return err
	}
	var (
		first      time.Time
		assemblers = map[deviceKey]map[string]*assembler{}
		otherLinks = map[uint32]int{}
		dropped    int
	)
	for {
		rec, err := cr.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if rec.link != linkUSBLinux && rec.link != linkUSBLinuxMmapped {
			otherLinks[rec.link]++
			continue
		}
		ev, err := parseUSBMon(rec)
		if err != nil {
			dropped++
			continue
		}
		dir, r, ok := ev.report()
		if !ok {
			continue
		}
		key := deviceKey{ev.bus, ev.device}
		if want != nil && key != *want {
			continue
		}
		if first.IsZero() {
			first = rec.ts
		}
		byDir := assemblers[key]
		if byDir == nil {
			byDir = map[string]*assembler{toDevice: newAssembler(toDevice), fromDevice: newAssembler(fromDevice)}
			assemblers[key] = byDir
		}
		data, start, n, err := byDir[dir].add(r, rec.ts)
		if err != nil {
			fmt.Fprintf(warn, "qcsniff: %.3f %s %v: report dropped: %v\n", rec.ts.Sub(first).Seconds(), dir, key, err)
			continue
		}
		if data == nil {
			continue
		}
		if err := emit(out, o, key, dir, start.Sub(first), n, data); err != nil {
			return err
		}
	}
	for link, n := range otherLinks {
		fmt.Fprintf(warn, "qcsniff: skipped %d packets of link type %d (not usbmon)\n", n, link)
	}
	if dropped > 0 {
		fmt.Fprintf(warn, "qcsniff: skipped %d truncated usbmon packets\n", dropped)
	}
	if len(assemblers) > 1 && want == nil {
		var keys []string
		for k := range assemblers {
			keys = append(keys, k.String())
		}
		fmt.Fprintf(warn, "qcsniff: several devices speak the protocol (%s); choose one with -device\n", strings.Join(keys, ", "))
	}
	if len(assemblers) == 0 {
		fmt.Fprintln(warn, "qcsniff: no Quad Cortex control reports found")
	}
	return nil
}

// frameJSON is the -json output.
type frameJSON struct {
	T         float64         `json:"t"`
	Device    string          `json:"device"`
	Direction string          `json:"direction"`
	Type      string          `json:"type"`
	TypeID    uint32          `json:"type_id"`
	RequestID *uint64         `json:"request_id,omitempty"`
	Reports   int             `json:"reports"`
	Encrypted bool            `json:"encrypted,omitempty"`
	Gzip      bool            `json:"gzip,omitempty"`
	Message   json.RawMessage `json:"message,omitempty"`
	Payload   string          `json:"payload_hex,omitempty"`
	Error     string          `json:"error,omitempty"`
}

func emit(out io.Writer, o options, key deviceKey, dir string, at time.Duration, reports int, data []byte) error {
	f, err := wire.ParseFrame(data)
	if err != nil {
		_, werr := fmt.Fprintf(out, "%10.3f %s %v\n", at.Seconds(), dir, err)
		return werr
	}
	name := strings.ToLower(f.Type.String())
	if (o.only != nil && !o.only[name]) || o.skip[name] {
		return nil
	}
	m, derr := wire.Decode(f)
	if m != nil && !o.raw {
		m = wire.Redact(m)
	}

	if o.json {
		j := frameJSON{
			T: at.Seconds(), Device: key.String(), Direction: map[string]string{toDevice: "host_to_device", fromDevice: "device_to_host"}[dir],
			Type: f.Type.String(), TypeID: uint32(f.Type), Reports: reports, Encrypted: f.Encrypted, Gzip: f.Gzip,
		}
		if o.hex {
			j.Payload = hex.EncodeToString(f.Payload)
		}
		if derr != nil {
			j.Error = derr.Error()
		} else {
			if id, ok := wire.RequestID(m); ok {
				j.RequestID = &id
			}
			j.Message, err = messageJSON(m)
			if err != nil {
				j.Error = err.Error()
			}
		}
		b, err := json.Marshal(j)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n", b)
		return err
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%10.3f %s ", at.Seconds(), dir)
	switch {
	case derr == nil:
		sb.WriteString(wire.Describe(f.Type, m, false))
	case errors.Is(derr, wire.ErrEncrypted):
		fmt.Fprintf(&sb, "%v (encrypted, %d bytes)", f.Type, len(f.Payload))
	default:
		fmt.Fprintf(&sb, "%v (%v, %d bytes)", f.Type, derr, len(f.Payload))
	}
	var flags []string
	if reports > 1 {
		flags = append(flags, fmt.Sprintf("%d reports", reports))
	}
	if f.Gzip {
		flags = append(flags, "gzip")
	}
	if len(flags) > 0 {
		fmt.Fprintf(&sb, " [%s]", strings.Join(flags, ", "))
	}
	if o.hex {
		fmt.Fprintf(&sb, "\n           payload %x", f.Payload)
	}
	_, err = fmt.Fprintln(out, sb.String())
	return err
}

func messageJSON(m proto.Message) (json.RawMessage, error) {
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
	if err != nil {
		return nil, err
	}
	// protojson varies its whitespace; re-encode compactly.
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}
