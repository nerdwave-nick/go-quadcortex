# coros4.2.0 library design brief

This brief says what the `coros4.2.0` Go module should look like to its users.
[`protocol.md`](protocol.md) says what goes over the wire. Where they seem to
disagree, the protocol document wins, and the disagreement is a bug in this
brief.

## Goals

- **Idiomatic Go and pleasant to use.** Small surface, `context.Context` on
  every call that talks to the device, typed values instead of raw integers,
  errors that work with `errors.Is` and `errors.As`, safe for concurrent use,
  and nothing to remember about protocol details.
- **Only proven operations.** The public API covers protocol.md Section 9
  and nothing else. An operation the protocol marks as unconfirmed is
  available, but its doc comment says so.
- **No input mute.** The Quad Cortex can't mute an input directly
  (protocol.md 9.8). Don't invent one: silencing a source is muting its
  row's output, and mapping "my mic" to a row is the caller's business.
- **State you can trust.** The client keeps the device's state current from
  the device's own pushes (protocol.md Section 8). Reading state is a cheap
  in-memory snapshot. A caller never has to poll for changes the device
  reports by itself.
- **No hidden I/O dependencies in the core.** The core package depends only on
  the standard library and the protobuf runtime. USB access is a separate
  package.
- **Testable without hardware.** Everything except the USB adapter runs
  against a fake device in tests.

## Non-goals

File management, cloud features, encrypted messages, firmware updates,
anything not in protocol.md Section 9, and compatibility with any other
library's API.

## Packages

The module is `github.com/nerdwave-nick/go-quadcortex/coros4.2.0`.

| Import path (relative to the module) | Package | Purpose |
|---|---|---|
| `.` (module root) | `quadcortex` | the client: connect, state, events, operations, value types |
| `hidraw` | `hidraw` | Linux USB transport on top of `github.com/nerdwave-nick/nw-hidraw` |
| `internal/wire` | `wire` | report framing, trailer, reassembly, message registry |
| `internal/pb` | `pb` | Go code generated from `schema/descriptors.binpb` (never exported) |

The root package is named `quadcortex` although its directory is
`coros4.2.0`, the same way `gopkg.in/yaml.v3` is package `yaml`. Users write:

```go
import (
	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/hidraw"
)
```

No public identifier exposes a protobuf type.

## Shape of the API

This is the intended shape, not a frozen signature list. Improve names and
details where Go convention suggests it, but keep the spirit: few concepts,
typed values, context first.

```go
// Connecting
t, err := hidraw.Open()                       // finds the unit; hidraw.OpenPath(path) for a specific node
dev, err := quadcortex.Connect(ctx, t)        // handshake (protocol.md 6.3), initial state read
defer dev.Close()                             // disconnect sequence (6.5), releases the transport

// Identity, from the connect
id := dev.Identity()                          // Release ("4.2.0" from zenos_git_hash), device type, name

// State: an immutable snapshot, kept current from pushes
st := dev.State()
st.Preset                                     // PresetRef{Setlist, Position, Factory} and the live preset's name
st.Scene                                      // quadcortex.Scene (A..H)
st.Dirty                                      // unsaved changes
st.Block(quadcortex.Cell{Row: quadcortex.Row2B, Column: 7}) // model hash, bypass per scene, parameters
st.OutputMuted(quadcortex.Row2B)
err = dev.Refresh(ctx)                        // re-read everything from the device

// Changes: typed events, from the device's pushes and from our own writes
events, stop := dev.Subscribe()               // buffered channel; stop() unsubscribes
for ev := range events {
	switch ev := ev.(type) {
	case quadcortex.SceneChanged:
	case quadcortex.PresetChanged:
	case quadcortex.BlockChanged:
	case quadcortex.DirtyChanged:
	case quadcortex.Disconnected:             // the last event; carries the cause
	}
}

// Operations: each returns once the device has acknowledged the change
// (protocol.md 5.4), or with an error
err = dev.SetScene(ctx, quadcortex.SceneB)
err = dev.RecallPreset(ctx, quadcortex.PresetRef{Setlist: "/media/p4/Presets/My Presets", Position: 3})
err = dev.SetBypass(ctx, cell, true)
err = dev.SetParameter(ctx, cell, index, 0.5)
err = dev.SetOutputMuted(ctx, quadcortex.Row2B, true)
err = dev.SetNoiseGate(ctx, quadcortex.Row2A, true)  // the row input's noise gate, protocol.md 9.8
err = dev.AddBlock(ctx, cell, modelHash)
err = dev.RemoveBlock(ctx, cell)
```

### Value types

- `Scene`: A..H, with `String()` returning `"A"`..`"H"` and a
  `ParseScene("c")` that accepts letters case-insensitively.
- `Row`: the four grid rows. Their user-facing names are `1A`, `1B`, `2A`,
  `2B`, for wire rows 0..3. Provide constants, `String()` and `ParseRow`.
- `Column`: 0..7, shown to users as 1..8.
- `Cell{Row, Column}`, with `ParseCell("2B/8")` in the user-facing form.
- `PresetRef{Setlist string; Position int; Factory bool}`.
- Constructors and parsers validate ranges. Operations reject invalid values
  before touching the device.

### The catalogue

What the unit knows about its block models (protocol.md 7.8), so callers can
use names and real units instead of indexes and 0..1:

```go
cat, err := dev.Catalogue(ctx)                // kept from the connect; read from the unit if that didn't
m, ok := cat.Model(block.Model)               // ModelInfo{ID, Name, BasedOn, Params}
p := m.Params[0]                              // ParamInfo{Index, Name, Unit, Min, Max, Default, Labels, ...}
v, err := p.Encode(-63)                       // real value → wire value for SetParameter; ErrInvalid outside the range
real := p.Decode(v)                           // wire value → real value
```

- `ParseCatalogue([]byte)` takes a `model_repo_payload`, so it can be tested and
  used without a unit. Parsing is done once, on first use, not during the
  connect. A malformed catalogue is an error from `Catalogue`, and never
  breaks a connection.
- `Catalogue`, `ModelInfo` and `ParamInfo` are immutable and safe to share.
- `ParamInfo` tells whether its scale is known (`Scaled()`), whether it can be
  set at all (`Settable()`: not a string, a meter or an empty one), whether the
  unit hides it (`Hidden`) and what it shows at its ends (`MinLabel`, `MidLabel`, `MaxLabel`).
  For a parameter without a known scale, Encode and Decode fail or say so;
  they never guess.
- A selector's labels are `Labels`; its position k is encoded by
  `EncodeLabel(label)` and read by `LabelAt(v)`, which picks the nearest.
  One whose labels depend on the preset (`Dynamic`) has neither `Labels` nor a
  known scale: the device sends its list with the block.

### Sources

A parameter that chooses a sidechain source has no labels in the catalogue; what it
offers depends on the preset (protocol.md 7.9). The state carries the list:

```go
p := block.Params[i]                          // Param; p.Sources is nil for every other parameter
p.Sources                                     // []Source{Name string, Cell Cell, IsBlock bool}, in the unit's order
v, err := p.EncodeSource(k)                   // position → wire value for SetParameter
k, ok := p.Source()                           // position the active scene's value stands at, if on one
```

Snapshots stay immutable and cheap: lists are shared, never modified. A
changed list is a change of its block.

### Connecting

- `Connect(ctx, transport, ...Option)`. Useful options:
  - `WithAnnouncedVersion(string)`: default `"4.2.0"`;
  - `WithConnectSequence(...)`: Cortex Control's order (protocol.md 6.3) is
    the default and the only one proven on hardware; other variants exist
    for experiments only.
  - `WithRequestIDBase(uint64)`: where request IDs start. Default: a base
    from 2^32 upwards, far above anything Cortex Control uses (protocol.md
    2.5 and 5.2), so the two can coexist on one hidraw node if the device
    allows it. Replies nobody asked for are tolerated;
  - `WithLogger(*slog.Logger)`: protocol-level debug logging, off by default.
- `Transport` is a small interface the core defines: `ReadReport(ctx)`,
  `WriteReport(ctx, []byte)`, `Close()`. Reports include the report ID byte.
  `hidraw` implements it, with `StallIsDelivered` set (protocol.md 2.3).

### Errors

- Sentinels: `ErrClosed`, `ErrDisconnected` (device lost, unplugged or
  stopped answering), `ErrNotAcknowledged` (a write got no echo within its
  timeout and a confirming read didn't show the change), `ErrInvalid` for
  rejected values.
- `ErrUnconfirmedWrite` for a write whose outcome is unknown: it may have
  reached the device. Callers must not blindly retry it.
- Wrap with context: which operation, which request.
- A canceled `ctx` returns `ctx.Err()`, wrapped where useful.

### Behaviour

- One background reader owns the transport. It reassembles frames, matches
  replies to requests by type and `request_id`, and applies pushes to the
  state before delivering events. A write's own echo updates state exactly
  once.
- KeepAlive per protocol.md 6.4. Detecting a dead device (read errors, no
  traffic for a long time) ends the session with `Disconnected`.
- Pushes the client doesn't model (meters, metronome, CPU load, unknown
  types, encrypted frames) are dropped silently, except at debug log level.
- No meter subscriptions unless a future API asks for them.
- `Device` methods are safe to call from multiple goroutines. Writes are
  serialized so each acknowledgement can be matched.
- Reconnecting is the caller's job: when `Disconnected` arrives, `Connect`
  again. A daemon can wrap this. The library stays simple.

## Tools in the repository

Separate modules under `coros4.2.0/tools/`, so their dependencies stay out
of the library:

- `qc`: a CLI for hardware checks and scripting. It covers status (identity,
  preset, scene, dirty, a cell), `scene [X]`, `preset <setlist> <pos>`,
  `bypass <cell> on|off`, `mute <row> on|off` (row output), `gate <row> on|off`,
  `watch` (events as JSON
  lines), with `-trace` to hex-dump reports and `-connect cc|burst|minimal`. It's
  the tool for the hardware validation run, so it must print clearly what it
  sent, what came back, and whether the result matched.
- `qcsniff`: decodes a Linux usbmon capture (pcap or pcapng, link types 220
  and 189) into messages with this module's wire package. It's for collecting
  evidence when a new CorOS release appears.

`tools/qcschema` (repository root) already exists and is CorOS-independent.

## Testing

- `internal/wire`: every fixture in `testdata/` round-trips byte-exactly where
  the protocol says the host encoding is deterministic. Reassembly handles
  multi-report frames, interleaved directions, bad lengths, and continuation
  without a start. A fuzz test must never panic.
- `quadcortex`: a fake device (an in-memory `Transport`) scripted from the
  fixtures and protocol.md. It must exercise the connect sequences, every
  operation including missing echoes, pushes updating state and producing
  events, request-ID correlation under concurrency, and disconnect.
- `go test -race ./...`, `go vet ./...` and `gofmt` must pass in every module.
- Package-level documentation with runnable `Example` functions for
  connecting, reading state, watching events and one operation.

## Done means

- All of the above builds and passes with no hardware attached.
- `qc` is ready for a supervised run on the unit, starting read-only.
- The README of the module explains installation, the hidraw permissions,
  that Cortex Control should be closed (coexistence is untested), and which
  operations are unconfirmed.
