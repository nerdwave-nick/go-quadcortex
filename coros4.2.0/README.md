# go-quadcortex for CorOS 4.2.0

```go
import (
	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/hidraw"
)
```

A Go client for the USB control protocol of a Neural DSP Quad Cortex running
**CorOS 4.2.0**, on Linux. It connects to the unit, keeps a copy of its state
current from the unit's own pushes (including changes made on the unit
itself), delivers typed events, and performs the operations the protocol
specification covers:

| Operation | Method | Evidence |
|---|---|---|
| switch scene | `SetScene` | confirmed |
| recall a preset | `RecallPreset` | confirmed; factory presets unconfirmed |
| bypass or enable a block | `SetBypass` | confirmed |
| change a block parameter | `SetParameter` | confirmed |
| mute or unmute a row's output | `SetOutputMuted` | confirmed |
| switch a row input's noise gate | `SetNoiseGate` | confirmed |
| add a block | `AddBlock` | observed |
| remove a block | `RemoveBlock` | observed |

"Observed" means Cortex Control was captured doing it on a unit running
CorOS 4.2.0 ([docs/protocol.md](docs/protocol.md), Section 9). "Confirmed"
means this library has also done it on such a unit, and its owner saw the
result (Section 12, E7 and E8). So far that is one unit. The default connect
sequence connected to it every time (E6). [`tools/qc`](tools/qc) is the tool
for checking another one.

There is no input mute: the Quad Cortex can't mute an input directly. To
silence a source, mute the output of the row it runs through.

## Install

```sh
go get github.com/nerdwave-nick/go-quadcortex/coros4.2.0
```

The module needs Go 1.25 or later. The package is called `quadcortex`; the
directory name says which CorOS release it speaks.

## Permissions

The unit's control interface appears as a `/dev/hidrawN` node, which is
usually root-only. A udev rule gives the user at the seat access:

```
# /etc/udev/rules.d/70-quad-cortex.rules
SUBSYSTEM=="hidraw", ATTRS{idVendor}=="152a", ATTRS{idProduct}=="880a", MODE="0660", TAG+="uaccess"
```

Then run `sudo udevadm control --reload && sudo udevadm trigger` and replug
the unit. `qc devices` lists the node it would use.

## Close Cortex Control first

Whether this library and Cortex Control can talk to the unit at the same
time is untested. Both would receive every reply, and Cortex Control resets
the unit's communication buffers when it connects. The library numbers its
requests far above Cortex Control's range (from 2³²) and tolerates replies it
didn't ask for, but quit Cortex Control before connecting. `Device.Close`
ends the session and releases the unit.

## Example

```go
t, err := hidraw.Open() // finds the unit; hidraw.OpenPath("/dev/hidraw3") for a given node
if err != nil {
	log.Fatal(err)
}
dev, err := quadcortex.Connect(ctx, t)
if err != nil {
	t.Close()
	log.Fatal(err)
}
defer dev.Close()

st := dev.State() // an immutable snapshot, no I/O
fmt.Println(st.Preset, st.PresetName, st.Scene, st.Dirty)

events, stop := dev.Subscribe()
defer stop()
go func() {
	for ev := range events {
		switch ev := ev.(type) {
		case quadcortex.SceneChanged:
			fmt.Println("scene", ev.Scene, "by", ev.Origin) // unit, client or other-host
		case quadcortex.Disconnected:
			fmt.Println("gone:", ev.Err)
		}
	}
}()

cell, _ := quadcortex.ParseCell("2B/8") // row 2B, column 8
if err := dev.SetBypass(ctx, cell, true); err != nil {
	log.Fatal(err)
}
```

Every operation returns once the unit has acknowledged it. The unit doesn't
echo every write (for instance, bypassing a bypassed block); then the client
reads the state back and decides. Errors wrap sentinels to test with
`errors.Is`:

- `ErrInvalid`: an argument was rejected; nothing was sent.
- `ErrNotAcknowledged`: no echo, and the unit doesn't show the change.
- `ErrUnconfirmedWrite`: the write may have reached the unit, but its
  outcome is unknown. Read the state before retrying.
- `ErrTimeout`, `ErrRejected`, `ErrDisconnected`, `ErrClosed`, `ErrCatalogue`.

Reconnecting is the caller's job: after `Disconnected`, call `Connect` again.
See the package documentation for the runnable examples.

## The catalogue

A block's parameters are numbered, and their values run from 0 to 1. The unit
itself knows what they mean, and `Device.Catalogue` returns that: each model's
name and its parameters' names, ranges, units, defaults and labels.

```go
cat, err := dev.Catalogue(ctx)
if err != nil {
	log.Fatal(err)
}
block, _ := dev.State().Block(cell)
model, _ := cat.Model(block.Model)

p := model.Params[0]       // THRESHOLD, -90 to 0 dB
v, err := p.Encode(-63)    // 0.4856; ErrInvalid outside the range
if err != nil {
	log.Fatal(err)
}
err = dev.SetParameter(ctx, cell, p.Index, v)
db, ok := p.Decode(v)      // -63, but for the rounding of a float32
```

Selectors have `Labels`, with `EncodeLabel` and `LabelAt`. The library never
guesses: where the catalogue names a limit whose value isn't known, `Scaled`
reports false, `Encode` fails and `Decode` returns false, and the parameter
has only its wire value. `Settable` tells values from texts and meters.
`ParseCatalogue` parses a payload without a unit.

What a parameter that chooses a sidechain source offers depends on the preset
(`Dynamic` in the catalogue), so the unit sends it with the block: it is in the
state, as `Param.Sources`, with `EncodeSource` and `Source` to choose one and
to read the choice.

## What is unconfirmed

- **Other connect sequences.** Only the default, `CortexControl`, works on
  hardware. With `WithReadBurst` and `Minimal` the unit sent its identity and
  then answered nothing (E6); they remain for experiments.
- **Factory presets.** Recalling one (`PresetRef.Factory`) was never
  observed.
- **Per-scene writes.** For a column whose bypass is per scene, or a
  parameter with one value per scene, which scenes a single write changes is
  unknown. The client assumes the active scene.
- **Curves in the catalogue.** That a scale given as points
  (`ParamInfo.Interpolated`) is linear between them was never checked.
- **Keepalive timeout.** How long the unit waits without a keepalive is
  unknown; the client sends one every second.
- **Other CorOS releases.** `Identity().Supported()` reports whether the
  unit runs 4.2.0. Other releases may work, or may not.

## Tools

Both tools are separate modules (their `go.mod` points at this directory),
so build them from a checkout:

```sh
cd coros4.2.0/tools/qc && go build      # or tools/qcsniff
```

- **`qc`** checks the unit by hand and runs scripts. It is read-only unless
  given a change command, asks before every change (unless `-yes`), and
  prints what it sent, what came back, whether the unit echoed, and whether
  the state read back from the unit matches. `-trace` hex-dumps every report
  to stderr (traces contain the unit's serial number: don't publish them),
  `-connect cc|burst|minimal` selects the connect sequence,
  `-read-ids on|off` and `-request-id-base N` control request IDs, and `qc watch`
  prints events as JSON lines. Run `qc -h`.
- **`qcsniff`** decodes a Linux usbmon capture (pcap or pcapng, link types
  220 and 189) into the protocol's messages, for collecting evidence when a
  new CorOS release appears. Run `qcsniff -h`.

## Layout

| Path | Contents |
|---|---|
| `.` | package `quadcortex`: connect, state, events, operations, catalogue |
| `hidraw/` | the Linux transport, on [nw-hidraw](https://github.com/nerdwave-nick/nw-hidraw) |
| `internal/wire/` | report framing, reassembly, message registry |
| `internal/pb/` | Go code generated from `schema/descriptors.binpb` (`go generate ./internal/pb`) |
| `internal/fakeqc/` | an in-memory unit for tests |
| `docs/protocol.md` | the protocol specification this module implements |
| `docs/library.md` | the design brief for this module |
| `schema/` | the message schemas recovered from Cortex Control 4.2.0 |
| `testdata/` | protocol fixtures |
| `tools/` | `qc` and `qcsniff` |

Not affiliated with Neural DSP; see the [repository README](../README.md).
