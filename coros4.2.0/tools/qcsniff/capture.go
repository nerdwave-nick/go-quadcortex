package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"time"
)

// Link types this tool understands (Linux usbmon).
const (
	linkUSBLinux        = 189 // 48-byte usbmon header
	linkUSBLinuxMmapped = 220 // 64-byte usbmon header
)

// record is one captured packet.
type record struct {
	link  uint32
	ts    time.Time
	data  []byte
	order binary.ByteOrder // byte order of the capturing host
}

// captureReader yields the records of a pcap or pcapng file.
type captureReader interface {
	next() (record, error) // io.EOF at the end
}

var errFormat = errors.New("not a pcap or pcapng file")

// openCapture detects the file format.
func openCapture(r io.Reader) (captureReader, error) {
	br := bufio.NewReaderSize(r, 1<<16)
	magic, err := br.Peek(4)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errFormat, err)
	}
	switch {
	case binary.BigEndian.Uint32(magic) == 0x0a0d0d0a:
		return &pcapng{r: br}, nil
	default:
		return newPcap(br)
	}
}

// pcap is the classic libpcap format.
type pcap struct {
	r     io.Reader
	order binary.ByteOrder
	nano  bool
	link  uint32
}

func newPcap(r io.Reader) (*pcap, error) {
	var h [24]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, fmt.Errorf("%w: %w", errFormat, err)
	}
	p := &pcap{r: r}
	switch m := binary.LittleEndian.Uint32(h[:4]); m {
	case 0xa1b2c3d4:
		p.order = binary.LittleEndian
	case 0xa1b23c4d:
		p.order, p.nano = binary.LittleEndian, true
	case 0xd4c3b2a1:
		p.order = binary.BigEndian
	case 0x4d3cb2a1:
		p.order, p.nano = binary.BigEndian, true
	default:
		return nil, errFormat
	}
	p.link = p.order.Uint32(h[20:24]) & 0x0fffffff // upper bits: FCS info
	return p, nil
}

const maxRecord = 1 << 24

func (p *pcap) next() (record, error) {
	var h [16]byte
	if _, err := io.ReadFull(p.r, h[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return record{}, fmt.Errorf("truncated record header: %w", err)
		}
		return record{}, err
	}
	sec, frac := p.order.Uint32(h[0:4]), p.order.Uint32(h[4:8])
	n := p.order.Uint32(h[8:12])
	if n > maxRecord {
		return record{}, fmt.Errorf("record of %d bytes", n)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(p.r, data); err != nil {
		return record{}, fmt.Errorf("truncated record: %w", err)
	}
	ns := int64(frac) * 1000
	if p.nano {
		ns = int64(frac)
	}
	return record{link: p.link, ts: time.Unix(int64(sec), ns), data: data, order: p.order}, nil
}

// pcapng is the pcap next generation format.
type pcapng struct {
	r      io.Reader
	order  binary.ByteOrder
	ifaces []iface
}

type iface struct {
	link uint32
	// perSecond is the number of timestamp units per second.
	perSecond uint64
}

const (
	blockSHB = 0x0a0d0d0a
	blockIDB = 1
	blockSPB = 3
	blockEPB = 6
)

func (p *pcapng) next() (record, error) {
	for {
		var h [8]byte
		if _, err := io.ReadFull(p.r, h[:]); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return record{}, fmt.Errorf("truncated block header: %w", err)
			}
			return record{}, err
		}
		typ := binary.LittleEndian.Uint32(h[0:4]) // SHB's type is a palindrome
		if typ == blockSHB {
			var bom [4]byte
			if _, err := io.ReadFull(p.r, bom[:]); err != nil {
				return record{}, fmt.Errorf("truncated section header: %w", err)
			}
			switch binary.LittleEndian.Uint32(bom[:]) {
			case 0x1a2b3c4d:
				p.order = binary.LittleEndian
			case 0x4d3c2b1a:
				p.order = binary.BigEndian
			default:
				return record{}, fmt.Errorf("%w: bad byte-order magic", errFormat)
			}
			total := p.order.Uint32(h[4:8])
			if total < 28 || total%4 != 0 || total > maxRecord {
				return record{}, fmt.Errorf("section header of %d bytes", total)
			}
			if _, err := io.CopyN(io.Discard, p.r, int64(total-12)); err != nil {
				return record{}, fmt.Errorf("truncated section header: %w", err)
			}
			p.ifaces = nil
			continue
		}
		if p.order == nil {
			return record{}, fmt.Errorf("%w: no section header", errFormat)
		}
		typ = p.order.Uint32(h[0:4])
		total := p.order.Uint32(h[4:8])
		if total < 12 || total%4 != 0 || total > maxRecord {
			return record{}, fmt.Errorf("block of %d bytes", total)
		}
		body := make([]byte, total-8)
		if _, err := io.ReadFull(p.r, body); err != nil {
			return record{}, fmt.Errorf("truncated block: %w", err)
		}
		body = body[:len(body)-4] // trailing length
		switch typ {
		case blockIDB:
			if len(body) < 8 {
				return record{}, fmt.Errorf("short interface block")
			}
			ifc := iface{link: uint32(p.order.Uint16(body[0:2])), perSecond: 1e6}
			p.parseIDBOptions(body[8:], &ifc)
			p.ifaces = append(p.ifaces, ifc)
		case blockEPB:
			if len(body) < 20 {
				return record{}, fmt.Errorf("short packet block")
			}
			id := p.order.Uint32(body[0:4])
			if int(id) >= len(p.ifaces) {
				return record{}, fmt.Errorf("packet for undeclared interface %d", id)
			}
			ts := uint64(p.order.Uint32(body[4:8]))<<32 | uint64(p.order.Uint32(body[8:12]))
			n := p.order.Uint32(body[12:16])
			if int(n) > len(body)-20 {
				return record{}, fmt.Errorf("packet block overruns")
			}
			ifc := p.ifaces[id]
			return record{link: ifc.link, ts: ifc.time(ts), data: body[20 : 20+n], order: p.order}, nil
		case blockSPB:
			if len(p.ifaces) == 0 || len(body) < 4 {
				return record{}, fmt.Errorf("simple packet block without interface")
			}
			n := min(int(p.order.Uint32(body[0:4])), len(body)-4)
			return record{link: p.ifaces[0].link, data: body[4 : 4+n], order: p.order}, nil
		}
		// Other blocks (statistics, name resolution, ...) are skipped.
	}
}

func (p *pcapng) parseIDBOptions(opts []byte, ifc *iface) {
	for len(opts) >= 4 {
		code, n := p.order.Uint16(opts[0:2]), int(p.order.Uint16(opts[2:4]))
		if code == 0 || 4+n > len(opts) {
			return
		}
		if code == 9 && n >= 1 { // if_tsresol
			v := opts[4]
			if v&0x80 == 0 && v <= 19 {
				ifc.perSecond = 1
				for range v {
					ifc.perSecond *= 10
				}
			} else if v&0x80 != 0 && v&0x7f <= 63 {
				ifc.perSecond = 1 << (v & 0x7f)
			}
		}
		opts = opts[4+(n+3)&^3:]
	}
}

func (i iface) time(ts uint64) time.Time {
	sec, rem := ts/i.perSecond, ts%i.perSecond
	hi, lo := bits.Mul64(rem, 1e9)
	ns, _ := bits.Div64(hi, lo, i.perSecond)
	return time.Unix(int64(sec), int64(ns))
}
