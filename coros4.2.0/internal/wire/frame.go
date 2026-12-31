// Package wire implements the transport framing of the Quad Cortex USB
// control protocol for CorOS 4.2.0 (protocol.md Sections 3 and 4): 129-byte
// HID reports, the frame trailer, reassembly of multi-report frames, and the
// registry that maps message types to protobuf messages.
//
// The package knows nothing about sessions or device state.
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Report layout (protocol.md 2.2 and 3.1).
const (
	// ReportSize is the size of every report in both directions, including
	// the report ID byte.
	ReportSize = 129
	// MaxReportData is the most frame data one report carries.
	MaxReportData = ReportSize - 3

	// HostReportID is the report ID of host-to-device (output) reports.
	HostReportID byte = 0x02
	// DeviceReportID is the report ID of device-to-host (input) reports.
	DeviceReportID byte = 0x01

	// FlagFirst marks the report that starts a frame.
	FlagFirst byte = 0x40
	// FlagLast marks the report that ends a frame.
	FlagLast byte = 0x80

	// TrailerSize is the size of the frame trailer.
	TrailerSize = 8

	// DefaultMaxFrame is the frame size above which a Reassembler gives up
	// (protocol.md 3.5 asks for at least 64 KiB; 1 MiB is ample).
	DefaultMaxFrame = 1 << 20
)

// Errors reported by the framing functions. A Reassembler that returns one of
// them has discarded the offending report and is ready for the next one.
var (
	ErrReportSize    = errors.New("wire: report is not 129 bytes")
	ErrReportID      = errors.New("wire: unexpected report ID")
	ErrDataLength    = errors.New("wire: report data length exceeds 126")
	ErrOrphan        = errors.New("wire: continuation without a FIRST report")
	ErrFrameTooLarge = errors.New("wire: frame exceeds the size limit")
	ErrShortFrame    = errors.New("wire: frame shorter than its trailer")
)

// Frame is one decoded frame: the payload as carried and the trailer fields
// (protocol.md 3.3).
type Frame struct {
	Type      Type
	Encrypted bool
	Gzip      bool
	// Opaque holds trailer bytes 6-7. The host sends zero; device values are
	// arbitrary and carry no meaning a receiver may rely on.
	Opaque [2]byte
	// Payload is the payload exactly as carried: still compressed when Gzip
	// is set, undecodable when Encrypted is set.
	Payload []byte
}

// ParseFrame splits the concatenated data of a frame's reports into payload
// and trailer. The returned Frame aliases b.
func ParseFrame(b []byte) (Frame, error) {
	if len(b) < TrailerSize {
		return Frame{}, fmt.Errorf("%w: %d bytes", ErrShortFrame, len(b))
	}
	t := b[len(b)-TrailerSize:]
	return Frame{
		Type:      Type(binary.LittleEndian.Uint32(t[0:4])),
		Encrypted: t[4] != 0,
		Gzip:      t[5] != 0,
		Opaque:    [2]byte{t[6], t[7]},
		Payload:   b[:len(b)-TrailerSize],
	}, nil
}

// Bytes returns the frame data: the payload followed by the trailer.
func (f Frame) Bytes() []byte {
	b := make([]byte, len(f.Payload), len(f.Payload)+TrailerSize)
	copy(b, f.Payload)
	b = binary.LittleEndian.AppendUint32(b, uint32(f.Type))
	return append(b, boolByte(f.Encrypted), boolByte(f.Gzip), f.Opaque[0], f.Opaque[1])
}

// Reports splits the frame into reports with the given report ID, following
// protocol.md 3.6: full 126-byte chunks, FIRST on the first, LAST on the last,
// zero padding.
func (f Frame) Reports(reportID byte) [][]byte {
	return Split(reportID, f.Bytes())
}

// Split splits frame data (payload plus trailer) into reports.
func Split(reportID byte, data []byte) [][]byte {
	n := (len(data) + MaxReportData - 1) / MaxReportData
	if n == 0 {
		n = 1
	}
	reports := make([][]byte, 0, n)
	for i := range n {
		chunk := data[i*MaxReportData : min((i+1)*MaxReportData, len(data))]
		r := make([]byte, ReportSize)
		r[0] = reportID
		r[1] = byte(len(chunk))
		if i == 0 {
			r[2] |= FlagFirst
		}
		if i == n-1 {
			r[2] |= FlagLast
		}
		copy(r[3:], chunk)
		reports = append(reports, r)
	}
	return reports
}

// Reassembler rebuilds frames from the reports of one direction
// (protocol.md 3.2). The zero value is not usable; use NewReassembler.
// A Reassembler is not safe for concurrent use.
type Reassembler struct {
	id     byte
	max    int
	buf    []byte
	active bool

	// Abandoned counts incomplete frames that were discarded because a new
	// FIRST report arrived before their LAST.
	Abandoned int
}

// NewReassembler returns a Reassembler that accepts reports with the given
// report ID and frames of at most maxFrame bytes (DefaultMaxFrame if
// maxFrame <= 0).
func NewReassembler(reportID byte, maxFrame int) *Reassembler {
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrame
	}
	return &Reassembler{id: reportID, max: maxFrame}
}

// Reset discards any incomplete frame.
func (r *Reassembler) Reset() {
	r.buf = r.buf[:0]
	r.active = false
}

// Add feeds one report. It returns the frame data (payload and trailer) when
// the report completes a frame, nil when more reports are needed, or an error
// when the report is rejected. The returned slice is owned by the caller.
//
// A FIRST report always starts a new frame, discarding an incomplete one. A
// continuation or LAST report without a preceding FIRST is rejected with
// ErrOrphan. Padding is ignored. A sender fills every report but the last;
// a short report in the middle of a frame is accepted all the same, since the
// frame is defined as the concatenation of the reports' data.
func (r *Reassembler) Add(report []byte) ([]byte, error) {
	if len(report) != ReportSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrReportSize, len(report))
	}
	if report[0] != r.id {
		return nil, fmt.Errorf("%w: 0x%02x", ErrReportID, report[0])
	}
	n := int(report[1])
	if n > MaxReportData {
		r.Reset()
		return nil, fmt.Errorf("%w: %d", ErrDataLength, n)
	}
	flags := report[2]
	data := report[3 : 3+n]
	first, last := flags&FlagFirst != 0, flags&FlagLast != 0

	if first {
		if r.active {
			r.Abandoned++
		}
		r.buf = r.buf[:0]
		r.active = true
	} else if !r.active {
		return nil, ErrOrphan
	}
	if len(r.buf)+n > r.max {
		r.Reset()
		return nil, fmt.Errorf("%w (%d bytes)", ErrFrameTooLarge, r.max)
	}
	r.buf = append(r.buf, data...)
	if !last {
		return nil, nil
	}
	frame := make([]byte, len(r.buf))
	copy(frame, r.buf)
	r.Reset()
	return frame, nil
}

func boolByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}
