# go-quadcortex

Go libraries for the USB control protocol of the Neural DSP Quad Cortex:
connect to the unit, follow its state (preset, scene, blocks, row mutes) as
it changes, and switch scenes, recall presets, bypass blocks and more, from
Go code on Linux.

The protocol isn't published and changes between CorOS releases, so the
repository holds **one Go module per CorOS release**, each in its own
directory:

| Directory | Module | CorOS |
|---|---|---|
| [`coros4.2.0/`](coros4.2.0) | `github.com/nerdwave-nick/go-quadcortex/coros4.2.0` | 4.2.0 |

Each module contains the protocol specification it was written from
(`docs/protocol.md`), the message schemas recovered from the matching Cortex
Control release (`schema/`), test fixtures, the library, and command-line
tools. Start with the [coros4.2.0 README](coros4.2.0/README.md).

[`tools/qcschema`](tools/qcschema) is a separate, release-independent
module that recovers the protobuf schemas embedded in a Cortex Control
release; a new `coros<version>/` module starts from its output.

## Versions

Modules are tagged `coros<release>/vX.Y.Z`, e.g. `coros4.2.0/v0.1.0`. The
library version is independent of the CorOS release: `coros4.2.0/v0.3.0` is
the third minor version of the library for CorOS 4.2.0.

## License

MIT, see [LICENSE](LICENSE).

This project is not affiliated with, endorsed by or supported by Neural DSP
Technologies. "Quad Cortex", "Cortex Control" and "CorOS" are names of Neural
DSP products, used here only to say what this software works with.
