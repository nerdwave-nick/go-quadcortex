package main

import (
	"bytes"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/apipb"
	"google.golang.org/protobuf/types/known/sourcecontextpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/typepb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// wellKnown are real schemas compiled into the Go runtime. Together they
// cover proto2 defaults and extension ranges (descriptor.proto), oneofs, maps
// and enums (struct.proto), and imports (type.proto, api.proto).
func wellKnown() []protoreflect.FileDescriptor {
	return []protoreflect.FileDescriptor{
		descriptorpb.File_google_protobuf_descriptor_proto,
		structpb.File_google_protobuf_struct_proto,
		anypb.File_google_protobuf_any_proto,
		sourcecontextpb.File_google_protobuf_source_context_proto,
		typepb.File_google_protobuf_type_proto,
		apipb.File_google_protobuf_api_proto,
		wrapperspb.File_google_protobuf_wrappers_proto,
	}
}

// appSchemas builds two application-style files by hand: proto3 optional
// scalars, nested types, a map, a oneof, a repeated enum, and an import
// between the two files.
func appSchemas(t *testing.T) []*descriptorpb.FileDescriptorProto {
	t.Helper()
	s := proto.String
	i32 := proto.Int32
	label := func(l descriptorpb.FieldDescriptorProto_Label) *descriptorpb.FieldDescriptorProto_Label { return &l }
	typ := func(t descriptorpb.FieldDescriptorProto_Type) *descriptorpb.FieldDescriptorProto_Type { return &t }
	opt, rep := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, descriptorpb.FieldDescriptorProto_LABEL_REPEATED

	common := &descriptorpb.FileDescriptorProto{
		Name:    s("common.proto"),
		Package: s("demo.common"),
		Syntax:  s("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name:  s("Action"),
			Value: []*descriptorpb.EnumValueDescriptorProto{{Name: s("CREATE"), Number: i32(0)}, {Name: s("READ"), Number: i32(3)}},
		}},
	}
	preset := &descriptorpb.FileDescriptorProto{
		Name:       s("Preset.proto"),
		Package:    s("demo"),
		Dependency: []string{"common.proto"},
		Syntax:     s("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: s("Preset"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: s("name"), Number: i32(1), Label: label(opt), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_STRING), Proto3Optional: proto.Bool(true), OneofIndex: i32(1), JsonName: s("name")},
				{Name: s("rows"), Number: i32(2), Label: label(rep), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_MESSAGE), TypeName: s(".demo.Preset.Row"), JsonName: s("rows")},
				{Name: s("labels"), Number: i32(3), Label: label(rep), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_MESSAGE), TypeName: s(".demo.Preset.LabelsEntry"), JsonName: s("labels")},
				{Name: s("scene"), Number: i32(4), Label: label(opt), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_UINT32), OneofIndex: i32(0), JsonName: s("scene")},
				{Name: s("text"), Number: i32(5), Label: label(opt), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_STRING), OneofIndex: i32(0), JsonName: s("text")},
				{Name: s("actions"), Number: i32(6), Label: label(rep), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_ENUM), TypeName: s(".demo.common.Action"), JsonName: s("actions")},
			},
			NestedType: []*descriptorpb.DescriptorProto{
				{Name: s("Row"), Field: []*descriptorpb.FieldDescriptorProto{
					{Name: s("level"), Number: i32(1), Label: label(opt), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_FLOAT), JsonName: s("level")},
				}},
				{Name: s("LabelsEntry"), Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)}, Field: []*descriptorpb.FieldDescriptorProto{
					{Name: s("key"), Number: i32(1), Label: label(opt), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_UINT32), JsonName: s("key")},
					{Name: s("value"), Number: i32(2), Label: label(opt), Type: typ(descriptorpb.FieldDescriptorProto_TYPE_STRING), JsonName: s("value")},
				}},
			},
			OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: s("target")}, {Name: s("_name")}},
		}},
	}
	// Prove the hand-built files are valid before using them as truth.
	files, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{common, preset}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := files.FindFileByPath("Preset.proto"); err != nil {
		t.Fatal(err)
	}
	return []*descriptorpb.FileDescriptorProto{common, preset}
}

func allTruth(t *testing.T) []*descriptorpb.FileDescriptorProto {
	truth := appSchemas(t)
	for _, f := range wellKnown() {
		truth = append(truth, protodesc.ToFileDescriptorProto(f))
	}
	return truth
}

// fakeBinary embeds serialized descriptors among random bytes. The app
// schemas sit back to back, as generated code often places them.
func fakeBinary(t *testing.T, files []*descriptorpb.FileDescriptorProto) []byte {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	junk := func(n int) []byte {
		b := make([]byte, n)
		rng.Read(b)
		return b
	}
	var out bytes.Buffer
	out.Write(junk(4096))
	for i, f := range files {
		raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(raw)
		if i != 0 { // files 0 and 1 are adjacent
			out.Write(junk(100 + rng.Intn(400)))
		}
	}
	out.Write(junk(4096))
	return out.Bytes()
}

func TestScanRecoversEmbeddedDescriptorsExactly(t *testing.T) {
	truth := allTruth(t)
	results, unresolved := Scan(fakeBinary(t, truth))
	if len(unresolved) > 0 {
		t.Fatalf("unresolved: %+v", unresolved)
	}
	got := map[string]*descriptorpb.FileDescriptorProto{}
	for _, r := range results {
		got[r.Proto.GetName()] = r.Proto
	}
	for _, want := range truth {
		if !proto.Equal(got[want.GetName()], want) {
			t.Errorf("%s not recovered exactly", want.GetName())
		}
	}
	if len(got) != len(truth) {
		t.Errorf("recovered %d files, want %d", len(got), len(truth))
	}
}

func TestScanIgnoresNoise(t *testing.T) {
	noise := []byte("junk \x0a\x09bad.proto and \x0a\x0bstill.proto\x12\xff\xff\xff\xff\xff more")
	results, unresolved := Scan(noise)
	if len(results) != 0 {
		t.Fatalf("results from noise: %d", len(results))
	}
	_ = unresolved
}

func TestDescriptorSetOrdersImportsFirst(t *testing.T) {
	results, _ := Scan(fakeBinary(t, allTruth(t)))
	position := map[string]int{}
	for i, f := range DescriptorSet(results).File {
		position[f.GetName()] = i
	}
	for _, r := range results {
		for _, dep := range r.Proto.GetDependency() {
			if position[dep] > position[r.Proto.GetName()] {
				t.Errorf("%s comes before its import %s", r.Proto.GetName(), dep)
			}
		}
	}
}

// TestScanRealBinary checks extraction against a real C++ binary when one is
// installed: libprotobuf embeds google/protobuf/descriptor.proto.
func TestScanRealBinary(t *testing.T) {
	matches, _ := filepath.Glob("/usr/lib*/libprotobuf.so*")
	if len(matches) == 0 {
		t.Skip("no libprotobuf installed")
	}
	data, err := os.ReadFile(matches[0])
	if err != nil {
		t.Skip(err)
	}
	results, _ := Scan(data)
	var recovered protoreflect.FileDescriptor
	for _, r := range results {
		if r.Proto.GetName() == "google/protobuf/descriptor.proto" {
			recovered = r.File
		}
	}
	if recovered == nil {
		t.Fatalf("descriptor.proto not recovered from %s", matches[0])
	}
	// Versions differ between the C++ library and the Go runtime, so compare
	// the core messages rather than byte equality.
	for _, name := range []protoreflect.Name{"FileDescriptorProto", "DescriptorProto", "FieldDescriptorProto", "EnumDescriptorProto"} {
		if recovered.Messages().ByName(name) == nil {
			t.Errorf("recovered descriptor.proto lacks %s", name)
		}
	}
}

// TestPrintRoundTripsThroughProtoc compiles the printed .proto files with
// protoc and requires the result to equal the original descriptors, apart
// from what Print deliberately omits.
func TestPrintRoundTripsThroughProtoc(t *testing.T) {
	protoc, err := exec.LookPath("protoc")
	if err != nil {
		t.Skip("protoc not installed")
	}
	truth := allTruth(t)
	results, _ := Scan(fakeBinary(t, truth))
	dir := t.TempDir()
	var names []string
	for _, r := range results {
		path := filepath.Join(dir, filepath.FromSlash(r.Proto.GetName()))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(Print(r.File)), 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, r.Proto.GetName())
	}
	out := filepath.Join(dir, "set.binpb")
	args := append([]string{"-I", dir, "--include_imports", "--descriptor_set_out=" + out}, names...)
	if msg, err := exec.Command(protoc, args...).CombinedOutput(); err != nil {
		t.Fatalf("protoc rejected printed files: %v\n%s", err, msg)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	set := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(raw, set); err != nil {
		t.Fatal(err)
	}
	compiled := map[string]*descriptorpb.FileDescriptorProto{}
	for _, f := range set.File {
		compiled[f.GetName()] = normalize(f)
	}
	for _, want := range truth {
		got, ok := compiled[want.GetName()]
		if !ok {
			t.Errorf("%s missing after round trip", want.GetName())
			continue
		}
		if w := normalize(want); !proto.Equal(got, w) {
			t.Errorf("%s changed in round trip\n got: %v\nwant: %v", want.GetName(), got, w)
		}
	}
}

// normalize drops what Print omits: json names, source info, and options
// other than packed, deprecated, map_entry and allow_alias.
func normalize(in *descriptorpb.FileDescriptorProto) *descriptorpb.FileDescriptorProto {
	f := proto.Clone(in).(*descriptorpb.FileDescriptorProto)
	f.SourceCodeInfo = nil
	f.Options = nil
	if f.GetSyntax() == "proto2" {
		f.Syntax = nil // protoc omits the default syntax
	}
	var fields func([]*descriptorpb.FieldDescriptorProto)
	fields = func(list []*descriptorpb.FieldDescriptorProto) {
		for _, field := range list {
			field.JsonName = nil
			if o := field.Options; o != nil {
				field.Options = &descriptorpb.FieldOptions{Packed: o.Packed, Deprecated: o.Deprecated}
				if field.Options.Packed == nil && field.Options.Deprecated == nil {
					field.Options = nil
				}
			}
		}
	}
	var enums func([]*descriptorpb.EnumDescriptorProto)
	enums = func(list []*descriptorpb.EnumDescriptorProto) {
		for _, e := range list {
			if e.Options != nil && e.Options.AllowAlias != nil {
				e.Options = &descriptorpb.EnumOptions{AllowAlias: e.Options.AllowAlias}
			} else {
				e.Options = nil
			}
			for _, v := range e.Value {
				v.Options = nil
			}
		}
	}
	var messages func([]*descriptorpb.DescriptorProto)
	messages = func(list []*descriptorpb.DescriptorProto) {
		for _, m := range list {
			if m.Options != nil && m.Options.MapEntry != nil {
				m.Options = &descriptorpb.MessageOptions{MapEntry: m.Options.MapEntry}
			} else {
				m.Options = nil
			}
			for _, r := range m.ExtensionRange {
				r.Options = nil
			}
			for _, o := range m.OneofDecl {
				o.Options = nil
			}
			fields(m.Field)
			fields(m.Extension)
			enums(m.EnumType)
			messages(m.NestedType)
		}
	}
	messages(f.MessageType)
	enums(f.EnumType)
	fields(f.Extension)
	return f
}
