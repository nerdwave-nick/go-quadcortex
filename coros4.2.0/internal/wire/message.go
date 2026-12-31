package wire

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
)

// Type is a message type: a value of CortexMessageType.Enum (protocol.md 4).
type Type uint32

// The message types this module uses (protocol.md 4).
const (
	TypeGrid              = Type(pb.CortexMessageType_Grid)
	TypeSetlistPosition   = Type(pb.CortexMessageType_SetlistPosition)
	TypeIOSettings        = Type(pb.CortexMessageType_IOSettings)
	TypeFile              = Type(pb.CortexMessageType_File)
	TypeIOMeter           = Type(pb.CortexMessageType_IOMeter)
	TypeGeneralSettings   = Type(pb.CortexMessageType_GeneralSettings)
	TypeVersion           = Type(pb.CortexMessageType_Version)
	TypeScene             = Type(pb.CortexMessageType_Scene)
	TypeMode              = Type(pb.CortexMessageType_Mode)
	TypeRecallPreset      = Type(pb.CortexMessageType_RecallPreset)
	TypeMasterVolume      = Type(pb.CortexMessageType_MasterVolume)
	TypeCloudLogin        = Type(pb.CortexMessageType_CloudLogin)
	TypeUndoRedo          = Type(pb.CortexMessageType_UndoRedo)
	TypeCPULoad           = Type(pb.CortexMessageType_CPULoad)
	TypeKeepAlive         = Type(pb.CortexMessageType_KeepAlive)
	TypeGlobalTempo       = Type(pb.CortexMessageType_GlobalTempo)
	TypePresetDirty       = Type(pb.CortexMessageType_PresetDirty)
	TypeGridModelMeter    = Type(pb.CortexMessageType_GridModelMeter)
	TypeConnection        = Type(pb.CortexMessageType_Connection)
	TypeModelRepo         = Type(pb.CortexMessageType_ModelRepo)
	TypeResetCommsBuffers = Type(pb.CortexMessageType_ResetCommsBuffers)
	TypeLicense           = Type(pb.CortexMessageType_License)
	TypeModelPreset       = Type(pb.CortexMessageType_ModelPreset)
)

// Range of message types that name a message (protocol.md 4).
const (
	minType = Type(pb.CortexMessageType_Grid)
	maxType = Type(pb.CortexMessageType_RemoteControl)
)

// String returns the enum name, e.g. "Grid", or "Type(N)" for values the
// schema doesn't name.
func (t Type) String() string {
	if name, ok := pb.CortexMessageType_Enum_name[int32(t)]; ok && t <= maxType {
		return name
	}
	return fmt.Sprintf("Type(%d)", uint32(t))
}

// Errors returned by Decode and Encode.
var (
	ErrEncrypted   = errors.New("wire: payload is encrypted")
	ErrUnknownType = errors.New("wire: message type not in the registry")
	ErrInflate     = errors.New("wire: cannot inflate gzip payload")
)

// registry maps message types to protobuf message types and back.
var (
	typeToMsg = map[Type]protoreflect.MessageType{}
	msgToType = map[protoreflect.FullName]Type{}
)

func init() {
	enum := pb.CortexMessageType_Enum(0).Descriptor()
	pkg := pb.File_ProductionAutomation_proto.Package()
	for i := range enum.Values().Len() {
		v := enum.Values().Get(i)
		t := Type(v.Number())
		if t < minType || t > maxType {
			continue
		}
		name := pkg.Append(protoreflect.Name(string(v.Name()) + "Message"))
		mt, err := protoregistry.GlobalTypes.FindMessageByName(name)
		if err != nil {
			// protocol.md 4: every named type has a message of that name.
			panic(fmt.Sprintf("wire: registry: %s: %v", name, err))
		}
		typeToMsg[t] = mt
		msgToType[name] = t
	}
}

// NewMessage returns a new, empty message of type t.
func NewMessage(t Type) (proto.Message, error) {
	mt, ok := typeToMsg[t]
	if !ok {
		return nil, fmt.Errorf("%w: %v", ErrUnknownType, t)
	}
	return mt.New().Interface(), nil
}

// TypeOf returns the message type of m.
func TypeOf(m proto.Message) (Type, bool) {
	t, ok := msgToType[m.ProtoReflect().Descriptor().FullName()]
	return t, ok
}

// maxInflated limits gzip payloads after inflation, as a guard against
// corrupt or hostile input.
const maxInflated = 16 << 20

// Plain returns the frame's protobuf encoding, inflating a gzip payload.
func (f Frame) Plain() ([]byte, error) {
	if f.Encrypted {
		return nil, ErrEncrypted
	}
	if !f.Gzip {
		return f.Payload, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(f.Payload))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInflate, err)
	}
	b, err := io.ReadAll(io.LimitReader(zr, maxInflated+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInflate, err)
	}
	if len(b) > maxInflated {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrInflate, maxInflated)
	}
	return b, nil
}

// Decode decodes the frame's payload into the message its trailer names.
// Encrypted frames fail with ErrEncrypted and types outside the registry with
// ErrUnknownType; a receiver skips such frames (protocol.md 3.4 and 4).
func Decode(f Frame) (proto.Message, error) {
	if f.Encrypted {
		return nil, ErrEncrypted
	}
	m, err := NewMessage(f.Type)
	if err != nil {
		return nil, err
	}
	b, err := f.Plain()
	if err != nil {
		return nil, err
	}
	if err := proto.Unmarshal(b, m); err != nil {
		return nil, fmt.Errorf("wire: decode %v: %w", f.Type, err)
	}
	return m, nil
}

// Marshal returns the deterministic protobuf encoding of m.
func Marshal(m proto.Message) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(m)
}

// EncodeFrame builds the plain host frame for m: no encryption, no
// compression, zero trailer bytes 6-7 (protocol.md 3.6).
func EncodeFrame(m proto.Message) (Frame, error) {
	t, ok := TypeOf(m)
	if !ok {
		return Frame{}, fmt.Errorf("%w: %s", ErrUnknownType, m.ProtoReflect().Descriptor().FullName())
	}
	b, err := Marshal(m)
	if err != nil {
		return Frame{}, fmt.Errorf("wire: encode %v: %w", t, err)
	}
	return Frame{Type: t, Payload: b}, nil
}

// Encode returns the host reports that carry m.
func Encode(m proto.Message) ([][]byte, error) {
	f, err := EncodeFrame(m)
	if err != nil {
		return nil, err
	}
	return f.Reports(HostReportID), nil
}

// RequestID returns m's request_id and whether the field is present.
func RequestID(m proto.Message) (uint64, bool) {
	r := m.ProtoReflect()
	fd := r.Descriptor().Fields().ByName("request_id")
	if fd == nil || fd.Kind() != protoreflect.Uint64Kind || !r.Has(fd) {
		return 0, false
	}
	return r.Get(fd).Uint(), true
}

// SetRequestID sets m's request_id, if the message has one.
func SetRequestID(m proto.Message, id uint64) {
	r := m.ProtoReflect()
	if fd := r.Descriptor().Fields().ByName("request_id"); fd != nil && fd.Kind() == protoreflect.Uint64Kind {
		r.Set(fd, protoreflect.ValueOfUint64(id))
	}
}

// Action returns m's action. Messages without an action field report
// ok == false. A plain proto3 enum is never absent, so CREATE (0) is what an
// unset action reads as (protocol.md 5.1).
func Action(m proto.Message) (pb.MessageAction_Enum, bool) {
	r := m.ProtoReflect()
	fd := r.Descriptor().Fields().ByName("action")
	if fd == nil || fd.Kind() != protoreflect.EnumKind || fd.Enum().FullName() != actionEnum {
		return 0, false
	}
	return pb.MessageAction_Enum(r.Get(fd).Enum()), true
}

// SetAction sets m's action, if the message has one.
func SetAction(m proto.Message, a pb.MessageAction_Enum) {
	r := m.ProtoReflect()
	if fd := r.Descriptor().Fields().ByName("action"); fd != nil && fd.Kind() == protoreflect.EnumKind && fd.Enum().FullName() == actionEnum {
		r.Set(fd, protoreflect.ValueOfEnum(protoreflect.EnumNumber(a)))
	}
}

var actionEnum = pb.MessageAction_Enum(0).Descriptor().FullName()

// identifying lists fields that identify the unit and must not be logged
// (protocol.md 7.1).
var identifying = map[protoreflect.FullName]bool{
	"cortex_protobuf_v2.VersionMessage.device_serial_number": true,
	"cortex_protobuf_v2.VersionMessage.mac_address":          true,
}

// Redact returns m, or a copy of m with the fields that identify the unit
// replaced by "<redacted>", so it can be logged or printed.
func Redact(m proto.Message) proto.Message {
	r := m.ProtoReflect()
	var c proto.Message
	for name := range identifying {
		fd := r.Descriptor().Fields().ByName(name.Name())
		if fd == nil || fd.Parent().FullName() != name.Parent() || !r.Has(fd) {
			continue
		}
		if c == nil {
			c = proto.Clone(m)
		}
		c.ProtoReflect().Set(fd, protoreflect.ValueOfString("<redacted>"))
	}
	if c == nil {
		return m
	}
	return c
}

// Summary renders a message for logs and tools: the type, the action and
// request ID when present, then the remaining fields in compact text form.
// Identifying fields are redacted. The text format is meant for people, not
// for parsing.
func Summary(t Type, m proto.Message) string { return Describe(t, m, true) }

// Describe is Summary with redaction optional, for tools whose output stays
// with the unit's owner.
func Describe(t Type, m proto.Message, redact bool) string {
	var sb strings.Builder
	sb.WriteString(t.String())
	if a, ok := Action(m); ok {
		sb.WriteByte(' ')
		sb.WriteString(a.String())
	}
	if id, ok := RequestID(m); ok {
		fmt.Fprintf(&sb, " request_id=%d", id)
	}
	if redact {
		m = Redact(m)
	}
	rest := proto.Clone(m)
	rr := rest.ProtoReflect()
	for _, name := range []protoreflect.Name{"action", "request_id"} {
		if fd := rr.Descriptor().Fields().ByName(name); fd != nil {
			rr.Clear(fd)
		}
	}
	if txt := compactText(rest); txt != "" {
		sb.WriteByte(' ')
		sb.WriteString(txt)
	}
	return sb.String()
}

// compactText renders m in prototext on one line with single spaces. The
// prototext package varies its whitespace on purpose; collapsing it keeps the
// output stable enough to read and diff.
func compactText(m proto.Message) string {
	b, err := prototext.MarshalOptions{}.Marshal(m)
	if err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	return strings.Join(strings.Fields(string(b)), " ")
}
