package quadcortex

import (
	"context"
	"fmt"
	"log/slog"
)

// Transport moves HID reports to and from the device. Reports are 129 bytes
// and include the report ID byte (protocol.md 2.2). The hidraw package
// provides the Linux implementation.
//
// A Device calls ReadReport from one goroutine and WriteReport from others,
// so the two must be safe to call concurrently. Both must return when ctx
// ends. WriteReport must treat the device's stall after a SET_REPORT as a
// successful delivery (protocol.md 2.3). Close must unblock pending calls.
type Transport interface {
	ReadReport(ctx context.Context) ([]byte, error)
	WriteReport(ctx context.Context, report []byte) error
	Close() error
}

// ConnectSequence selects what Connect sends after the handshake
// (protocol.md 6.3).
type ConnectSequence uint8

const (
	// WithReadBurst follows the handshake with Cortex Control's burst of
	// READs (protocol.md 6.1), minus the encrypted, cloud and listing
	// messages. This is what the device has been seen to accept, and the
	// default.
	WithReadBurst ConnectSequence = iota
	// Minimal sends only the handshake and the reads the client needs.
	// Unconfirmed: the device has not been seen to accept it.
	Minimal
)

// String returns "burst" or "minimal".
func (s ConnectSequence) String() string {
	switch s {
	case WithReadBurst:
		return "burst"
	case Minimal:
		return "minimal"
	}
	return fmt.Sprintf("ConnectSequence(%d)", uint8(s))
}

// DefaultRequestIDBase is where request IDs start unless WithRequestIDBase
// says otherwise: far above the IDs Cortex Control uses (protocol.md 2.5).
const DefaultRequestIDBase uint64 = 1 << 32

// DefaultAnnouncedVersion is the Cortex Control version Connect announces.
const DefaultAnnouncedVersion = "4.2.0"

// Option configures Connect.
type Option func(*config)

type config struct {
	version  string
	sequence ConnectSequence
	idBase   uint64
	log      *slog.Logger
	timing   timing
}

func defaultConfig() config {
	return config{
		version:  DefaultAnnouncedVersion,
		sequence: WithReadBurst,
		idBase:   DefaultRequestIDBase,
		log:      slog.New(slog.DiscardHandler),
		timing:   defaultTiming,
	}
}

// WithAnnouncedVersion sets the Cortex Control version announced in the
// handshake. The default is "4.2.0".
func WithAnnouncedVersion(v string) Option {
	return func(c *config) { c.version = v }
}

// WithConnectSequence selects the connect variant. The default is
// WithReadBurst.
func WithConnectSequence(s ConnectSequence) Option {
	return func(c *config) { c.sequence = s }
}

// WithRequestIDBase sets the first request ID. IDs count upwards from there
// and are never 0. The default is DefaultRequestIDBase (2^32), so this client
// and Cortex Control don't take each other's replies for their own.
func WithRequestIDBase(base uint64) Option {
	return func(c *config) { c.idBase = base }
}

// WithLogger enables protocol-level logging: every message sent and received
// at debug level, anomalies at warn level. Fields that identify the unit are
// redacted. Logging is off by default.
func WithLogger(l *slog.Logger) Option {
	return func(c *config) {
		if l != nil {
			c.log = l
		}
	}
}
