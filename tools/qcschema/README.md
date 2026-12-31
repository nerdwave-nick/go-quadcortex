# qcschema

Recovers the protobuf schemas a program embeds, such as the Cortex Control
application. Each `coros*` module of go-quadcortex is generated from schemas
recovered this way from the matching Cortex Control release.

Programs built with the full C++ or Go protobuf runtime embed every compiled
`.proto` file as a serialized `FileDescriptorProto`. qcschema finds those
descriptors and rebuilds them, resolving imports between them. It writes:

- `descriptors.binpb`: a `FileDescriptorSet` with every recovered file, each
  after its imports. Generate code from it directly:
  `protoc --descriptor_set_in=descriptors.binpb --go_out=… File.proto`
- one readable `.proto` file per recovered schema. Type references are
  fully qualified, and options that don't affect the wire format or the
  generated types are left out.

```sh
cd tools/qcschema
CGO_ENABLED=0 go build -o qcschema .

./qcschema -o out "/path/to/Cortex Control.exe"   # a file
./qcschema -o out "/path/to/install/folder"       # or every file under a folder
```

The protobuf runtime's own `google/protobuf/*` schemas stay in the descriptor
set when imported, but are only written as `.proto` files with `-all`.

## How it finds them

1. Every `FileDescriptorProto` starts with its file name (field 1). qcschema
   looks for `0x0a <length> <name>.proto` sequences.
2. From each match it walks protobuf fields forward. It accepts only
   `FileDescriptorProto` field numbers with the right wire types, in
   non-decreasing order, because C++ and Go serializers write fields in
   field-number order. That keeps adjacent descriptors from running together.
3. It tries the longest such sequence first. A sequence counts as a recovered
   schema only if:
   - it unmarshals with no unknown fields;
   - it declares a package or at least one type;
   - it builds into a valid descriptor.
4. A file whose imports haven't been recovered yet waits for a later pass. It
   never falls back to a shorter prefix that would silently drop fields.

The tests check exact recovery from a synthetic binary, extraction from the
system's libprotobuf, and that the printed `.proto` files compile back to the
same descriptors with `protoc`.
