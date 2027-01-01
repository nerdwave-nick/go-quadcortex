// Package fakeqc is an in-memory Quad Cortex for tests. A Unit implements the
// quadcortex Transport interface and answers like the device does in the
// evidence behind protocol.md: the handshake, READs, the acknowledgement
// pattern of writes, scene deltas, preset recalls, and changes made "on the
// unit". Knobs in Options make it misbehave: missing echoes, ignored writes,
// a rejected version, silence.
//
// The Unit also checks what the host sends: report size, report ID, zero
// padding and zero trailer bytes. A violation fails the write and is kept in
// Err.
package fakeqc

import (
	"errors"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// Errors returned by the Unit's transport methods.
var (
	ErrClosed    = errors.New("fakeqc: closed")
	ErrUnplugged = errors.New("fakeqc: unplugged")
)

// Setlist is the setlist of the default library.
const Setlist = "/media/p4/Presets/Test Setlist"

// Model hashes used by the default presets.
const (
	InputControlHash  = 28000
	OutputControlHash = 23000
)

// SidechainHash is a model whose parameter SidechainParam chooses a sidechain
// source. The unit lists the sources with it (protocol.md 7.9). No default
// preset has one.
const (
	SidechainHash  = 7100
	SidechainParam = 1
)

// Options change how the Unit behaves. Zero values mean "like the device".
type Options struct {
	// RejectVersion answers the version announcement with
	// cortex_control_version_valid:false.
	RejectVersion bool
	// NoVersionReply ignores the version announcement.
	NoVersionReply bool
	// NoResetReplies ignores this many ResetCommsBuffers requests, then
	// answers (-1: never answer).
	NoResetReplies int
	// DropAck reports whether to swallow the UndoRedo and the echo of a
	// write; the write is still applied. Nil acknowledges every write.
	DropAck func(t wire.Type, requestID uint64) bool
	// IgnoreWrites makes the unit neither apply nor acknowledge writes.
	IgnoreWrites bool
	// IgnoreReads leaves READs unanswered.
	IgnoreReads bool
	// SourcePerScene makes the parameter of a new sidechain block keep one
	// value per scene. When its list changes, the unit sends it with the
	// active scene's value only.
	SourcePerScene bool
	// ModelRepo is the model_repo_payload the unit answers a ModelRepo READ
	// with. Nil means PackCatalogue(Catalogue), and an empty slice a reply
	// without a payload.
	ModelRepo []byte
	// Silent drops everything the unit would send.
	Silent bool
	// DirtyDelay is the delay of PresetDirty pushes (default 150 ms).
	DirtyDelay time.Duration
	// IdentityDelay delays the answer to a Version READ, and the unit
	// drops every request that arrives meanwhile: the behaviour the first
	// hardware run suggested (the identity came after about 0.5 s and
	// requests sent meanwhile went unanswered).
	IdentityDelay time.Duration
}

// Message is a decoded message the host sent.
type Message struct {
	Type wire.Type
	Msg  proto.Message
}

type presetKey struct {
	folder   string
	position uint32
	factory  bool
}

// Unit is a fake Quad Cortex. Its methods are safe for concurrent use.
type Unit struct {
	mu        sync.Mutex
	opts      Options
	queue     [][]byte
	wake      chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	unplugged chan struct{}
	plugOnce  sync.Once
	ra        *wire.Reassembler
	err       error
	received  []Message

	identity  *pb.VersionMessage
	library   map[presetKey]*pb.BinaryPreset
	pos       presetKey
	live      *pb.BinaryPreset
	scene     uint32
	dirty     bool
	connected bool
	resets    int
	opaque    uint16
	busyUntil time.Time
	dropped   []Message
}

// New returns a Unit with the default library loaded at position 0.
func New(opts Options) *Unit {
	if opts.DirtyDelay == 0 {
		opts.DirtyDelay = 150 * time.Millisecond
	}
	u := &Unit{
		opts:      opts,
		wake:      make(chan struct{}, 1),
		closed:    make(chan struct{}),
		unplugged: make(chan struct{}),
		ra:        wire.NewReassembler(wire.HostReportID, 0),
		identity: &pb.VersionMessage{
			Action:             pb.MessageAction_UPDATE,
			ZenosGitHash:       proto.String("4.2.0"),
			AppFwVersion:       proto.String("abcd"),
			DeviceSerialNumber: proto.String("FAKE-SERIAL"),
			DeviceType:         pb.VersionMessage_QC.Enum(),
			CustomName:         proto.String("Fake Cortex"),
			MacAddress:         proto.String("00:00:00:00:00:00"),
		},
		library: map[presetKey]*pb.BinaryPreset{},
	}
	for i, name := range []string{"Clean", "Crunch", "Lead"} {
		u.library[presetKey{Setlist, uint32(i), false}] = MakePreset(name, i)
	}
	u.pos = presetKey{Setlist, 0, false}
	u.live = proto.Clone(u.library[u.pos]).(*pb.BinaryPreset)
	u.scene = u.live.GetDefaultScene()
	return u
}
