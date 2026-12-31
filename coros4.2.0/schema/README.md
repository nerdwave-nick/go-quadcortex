# CorOS 4.2.0 message schemas

The protobuf schemas that Cortex Control 4.2.0 uses to talk to a Quad Cortex
running CorOS 4.2.0, recovered from the Cortex Control 4.2.0 program with
[`tools/qcschema`](../../tools/qcschema). They are Neural DSP's message
definitions. Nothing here was written by hand.

| File | Contents |
|---|---|
| `descriptors.binpb` | `FileDescriptorSet` with both files plus the `google/protobuf` files they import. Generate code from this. |
| `ProductionAutomation.proto` | Package `cortex_protobuf_v2`: every message exchanged over USB (154 messages, 34 enums), including the `CortexMessageType` registry. |
| `Preset.proto` | No package: `BinaryPreset` and the grid structures (`Chain`, `Model`, `Param`, `Bypass`, …) it embeds. |

The `.proto` files are qcschema's readable rendering of the descriptors.
Type references are fully qualified, and options that don't affect the wire
format are left out. `descriptors.binpb` is the authoritative copy.

## Generating Go code

```sh
protoc --descriptor_set_in=descriptors.binpb \
  --go_out=OUT --go_opt=paths=source_relative \
  --go_opt=MPreset.proto=IMPORT/PATH/pb \
  --go_opt=MProductionAutomation.proto=IMPORT/PATH/pb \
  Preset.proto ProductionAutomation.proto
```

Both files go into one Go package. The schemas carry no `go_package` option,
so the `M` flags choose the import path. The protocol specification is in
[`../docs/protocol.md`](../docs/protocol.md).

## Regenerating for another release

Run qcschema on the matching Cortex Control release. Diff the new `.proto`
files against these to see what changed in the protocol.
