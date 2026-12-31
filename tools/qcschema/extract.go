package main

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// candidate is one place in the input where a serialized FileDescriptorProto
// may start, with every offset at which a well-ordered field sequence could
// end. The longest end that yields a valid descriptor wins.
type candidate struct {
	name   string
	offset int
	ends   []int // ascending
}

// Result is one recovered schema file.
type Result struct {
	Proto  *descriptorpb.FileDescriptorProto
	File   protoreflect.FileDescriptor
	Offset int // byte offset in the scanned input
}

// Unresolved is a candidate that parsed but could not be built into a
// descriptor, usually because a dependency was not found.
type Unresolved struct {
	Name   string
	Offset int
	Err    error
}

// Scan finds every serialized FileDescriptorProto embedded in data and builds
// the ones whose dependencies resolve, using found files first and the Go
// protobuf runtime's well-known types as a fallback.
func Scan(data []byte) ([]Result, []Unresolved) {
	candidates := findCandidates(data)

	built := map[string]Result{}
	pending := map[string][]candidate{}
	for _, c := range candidates {
		pending[c.name] = append(pending[c.name], c)
	}
	lastErr := map[string]Unresolved{}

	// Resolve iteratively: a file can only be built once its imports are.
	for progress := true; progress && len(pending) > 0; {
		progress = false
		names := sortedKeys(pending)
		for _, name := range names {
			for _, c := range pending[name] {
				result, err := build(data, c, built)
				if err == nil {
					built[name] = result
					delete(pending, name)
					delete(lastErr, name)
					progress = true
					break
				}
				lastErr[name] = Unresolved{Name: name, Offset: c.offset, Err: err}
			}
		}
	}

	results := make([]Result, 0, len(built))
	for _, name := range sortedKeys(built) {
		results = append(results, built[name])
	}
	unresolved := make([]Unresolved, 0, len(lastErr))
	for _, name := range sortedKeys(lastErr) {
		unresolved = append(unresolved, lastErr[name])
	}
	return results, unresolved
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// findCandidates locates `0x0a <len> <name>.proto` sequences: field 1 (name)
// of a FileDescriptorProto, which serializers always emit first.
func findCandidates(data []byte) []candidate {
	var candidates []candidate
	seen := map[int]bool{}
	suffix := []byte(".proto")
	for from := 0; ; {
		at := bytes.Index(data[from:], suffix)
		if at < 0 {
			break
		}
		end := from + at + len(suffix)
		from = end
		for nameLen := len(suffix) + 1; nameLen <= 512 && nameLen <= end; nameLen++ {
			nameStart := end - nameLen
			if !validNameByte(data[nameStart]) {
				break // names are contiguous printable runs
			}
			varintLen := protowire.SizeVarint(uint64(nameLen))
			tag := nameStart - varintLen - 1
			if tag < 0 || data[tag] != 0x0a {
				continue
			}
			length, n := protowire.ConsumeVarint(data[tag+1:])
			if n != varintLen || int(length) != nameLen {
				continue
			}
			if seen[tag] {
				break
			}
			name := string(data[nameStart:end])
			if ends := fieldEnds(data, tag); len(ends) > 0 {
				seen[tag] = true
				candidates = append(candidates, candidate{name: name, offset: tag, ends: ends})
			}
			break
		}
	}
	return candidates
}

func validNameByte(b byte) bool {
	return b == '_' || b == '.' || b == '/' || b == '-' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// FileDescriptorProto field numbers and their wire types.
var fileFields = map[protowire.Number]protowire.Type{
	1: protowire.BytesType, // name
	2: protowire.BytesType, // package
	3: protowire.BytesType, // dependency
	4: protowire.BytesType, // message_type
	5: protowire.BytesType, // enum_type
	6: protowire.BytesType, // service
	7: protowire.BytesType, // extension
	8: protowire.BytesType, // options
	9: protowire.BytesType, // source_code_info
	// 10 public_dependency and 11 weak_dependency: varint or packed bytes
	12: protowire.BytesType,  // syntax
	14: protowire.VarintType, // edition
}

// fieldEnds walks fields from offset while they form a plausible
// FileDescriptorProto: known field numbers with the right wire types, in
// non-decreasing order (C++ and Go serializers emit fields by number), and
// name only once. It returns the offset after each field.
func fieldEnds(data []byte, offset int) []int {
	var ends []int
	last := protowire.Number(0)
	for pos := offset; pos < len(data); {
		number, typ, n := protowire.ConsumeTag(data[pos:])
		if n < 0 || number < last || (number == 1 && last == 1) {
			break
		}
		switch number {
		case 10, 11:
			if typ != protowire.VarintType && typ != protowire.BytesType {
				return ends
			}
		default:
			want, known := fileFields[number]
			if !known || typ != want {
				return ends
			}
		}
		m := protowire.ConsumeFieldValue(number, typ, data[pos+n:])
		if m < 0 {
			break
		}
		pos += n + m
		last = number
		ends = append(ends, pos)
	}
	return ends
}

// errMissingImport marks a candidate whose longest field sequence is sound
// but imports a file that has not been recovered yet. It must wait for a
// later pass: falling back to a shorter prefix would silently drop the
// imports and everything after them.
var errMissingImport = errors.New("import not recovered yet")

// build tries the candidate's possible ends from longest to shortest and
// returns the first that unmarshals and builds into a valid descriptor. A
// missing import stops the search with errMissingImport.
func build(data []byte, c candidate, built map[string]Result) (Result, error) {
	resolver := &fallbackResolver{built: built}
	var firstErr error
	for i := len(c.ends) - 1; i >= 0; i-- {
		raw := data[c.offset:c.ends[i]]
		fd := &descriptorpb.FileDescriptorProto{}
		if err := (proto.UnmarshalOptions{}).Unmarshal(raw, fd); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if fd.GetName() != c.name || len(fd.ProtoReflect().GetUnknown()) > 0 || !declaresSomething(fd) {
			continue
		}
		if missing := missingImport(fd, resolver); missing != "" {
			return Result{}, fmt.Errorf("%w: %s", errMissingImport, missing)
		}
		file, err := protodesc.NewFile(fd, resolver)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		return Result{Proto: fd, File: file, Offset: c.offset}, nil
	}
	if firstErr == nil {
		firstErr = errors.New("no field sequence formed a descriptor")
	}
	return Result{}, firstErr
}

// declaresSomething rejects name-only matches: a newline byte, a length and
// a "*.proto" string in ordinary data would otherwise parse as an empty file.
func declaresSomething(fd *descriptorpb.FileDescriptorProto) bool {
	return fd.GetPackage() != "" || len(fd.GetMessageType()) > 0 || len(fd.GetEnumType()) > 0 ||
		len(fd.GetService()) > 0 || len(fd.GetExtension()) > 0
}

func missingImport(fd *descriptorpb.FileDescriptorProto, resolver *fallbackResolver) string {
	for _, dep := range fd.GetDependency() {
		if _, err := resolver.FindFileByPath(dep); err != nil {
			return dep
		}
	}
	return ""
}

// fallbackResolver resolves imports against recovered files first, then the
// well-known types compiled into the Go protobuf runtime.
type fallbackResolver struct{ built map[string]Result }

func (r *fallbackResolver) FindFileByPath(path string) (protoreflect.FileDescriptor, error) {
	if result, ok := r.built[path]; ok {
		return result.File, nil
	}
	if strings.HasPrefix(path, "google/protobuf/") {
		return protoregistry.GlobalFiles.FindFileByPath(path)
	}
	return nil, fmt.Errorf("import %q not found: %w", path, protoregistry.NotFound)
}

func (r *fallbackResolver) FindDescriptorByName(name protoreflect.FullName) (protoreflect.Descriptor, error) {
	for _, result := range r.built {
		if d := findInFile(result.File, name); d != nil {
			return d, nil
		}
	}
	return protoregistry.GlobalFiles.FindDescriptorByName(name)
}

func findInFile(file protoreflect.FileDescriptor, name protoreflect.FullName) protoreflect.Descriptor {
	if !strings.HasPrefix(string(name), string(file.Package())) {
		return nil
	}
	var visit func(protoreflect.MessageDescriptors) protoreflect.Descriptor
	visit = func(messages protoreflect.MessageDescriptors) protoreflect.Descriptor {
		for i := 0; i < messages.Len(); i++ {
			m := messages.Get(i)
			if m.FullName() == name {
				return m
			}
			if d := enumIn(m.Enums(), name); d != nil {
				return d
			}
			if d := visit(m.Messages()); d != nil {
				return d
			}
		}
		return nil
	}
	if d := enumIn(file.Enums(), name); d != nil {
		return d
	}
	return visit(file.Messages())
}

func enumIn(enums protoreflect.EnumDescriptors, name protoreflect.FullName) protoreflect.Descriptor {
	for i := 0; i < enums.Len(); i++ {
		if enums.Get(i).FullName() == name {
			return enums.Get(i)
		}
	}
	return nil
}

// DescriptorSet orders results so every file follows its imports, as protoc
// expects for --descriptor_set_in.
func DescriptorSet(results []Result) *descriptorpb.FileDescriptorSet {
	byName := map[string]Result{}
	for _, r := range results {
		byName[r.Proto.GetName()] = r
	}
	set := &descriptorpb.FileDescriptorSet{}
	done := map[string]bool{}
	var add func(name string)
	add = func(name string) {
		r, ok := byName[name]
		if !ok || done[name] {
			return
		}
		done[name] = true
		for _, dep := range r.Proto.GetDependency() {
			add(dep)
		}
		set.File = append(set.File, r.Proto)
	}
	for _, name := range sortedKeys(byName) {
		add(name)
	}
	return set
}
