# Quad Cortex USB control protocol: CorOS 4.2.0

Status: draft, first-party evidence only (2026-12-31)  
Applies to: Quad Cortex units running CorOS 4.2.0, as driven by Cortex Control 4.2.0

This document specifies the USB control protocol between a host and a Quad
Cortex running CorOS 4.2.0, to the extent the evidence listed in Section 12
supports. It is the input for implementing the `coros4.2.0` module. It covers
what a client needs to connect, track the device's state, and perform a small
set of operations that were observed working. It does not try to describe
every message the schemas define.

Neural DSP does not publish this protocol. Everything here was observed on
one unit, and any CorOS release may change it.

## 0. Conventions

**MUST**, **SHOULD** and **MAY** have their usual meanings. A statement
without them is an observation.

**Host** is the computer, **device** is the Quad Cortex.
- A **report** is one 129-byte HID report.
- A **frame** is the payload carried by one or more reports.
- A **message** is the protobuf message a frame decodes to.
- A **reply** is a device message caused by a host request.
- A **push** is a device message the host didn't ask for at that moment.

Evidence is cited in brackets:
- **[E1 17.209 → Grid]** is the frame at 17.209 s in the Cortex Control
  capture, travelling host to device (`→`) or device to host (`←`), decoded as
  the named message type. Times are seconds after the first HID report of the
  capture.
- **[E2 disable 13.333 → Grid]** is the same for the qcbypass session traces.
- **[E3 18.649 → Grid]** is the same for the second Cortex Control capture,
  **[E4 16.086 ← Scene]** for the third and **[E5 8.690 ← RecallPreset]** for
  the fourth. Times count from each session's first HID report.
- **[E6 cc 0.454 ←]** is the same for the `qc -trace` runs of this
  repository's client, named by their connect variant or flags, and
  **[E7 bypass]** for its write runs, named by command.
- **[S Message.field]** is a fact from the recovered schemas in
  [`../schema`](../schema).
- **[E1 statistics]** is a count over every HID transfer in the capture, and
  **[E1 configuration]** the USB descriptors recorded in it. **[E3
  statistics]** is the same for E3.

Message names are written without the `cortex_protobuf_v2.` package prefix,
e.g. `GridMessage`. The types from `Preset.proto` (`BinaryPreset`, `Chain`,
…) have no package.

Values that identify the unit are never reproduced: serial number, MAC
address, firmware hashes, cloud or license data. Neither are the owner's
preset and setlist names. Placeholders stand in where a shape matters.

## 1. Scope

In scope:
- USB transport and HID report framing;
- the message registry;
- request/reply correlation;
- connecting, keeping a session alive and disconnecting;
- reading the state a client needs (identity, loaded preset, scene, unsaved
  changes, live preset content, I/O settings);
- pushes a client must tolerate, including changes made on the unit;
- the operations in Section 9.

Out of scope:
- encrypted messages (`LicenseMessage`, `CloudLoginMessage`);
- cloud features;
- file management;
- firmware updates;
- every operation not listed in Section 9.

Section 11 lists what the evidence leaves open.

## 2. USB transport

### 2.1 Device identification

The device descriptor reports vendor ID `0x152a`, product ID `0x880a`,
`bcdUSB` 2.00 and `bcdDevice` 1.00 [E1 configuration]. The configuration has
six interfaces:

| Interface | Class | Endpoints |
|---|---|---|
| 0 | Audio control (01/01) | none |
| 1 | Audio streaming (01/02), alt 1 | isochronous OUT 0x03 |
| 2 | Audio streaming (01/02), alt 1 | isochronous IN 0x82 |
| 3 | Audio control (01/01) | none |
| 4 | MIDI streaming (01/03) | bulk OUT 0x04, bulk IN 0x84 |
| 5 | **HID (03/00/00)** | **interrupt IN 0x81**, max packet 128, interval 1 |

The control protocol runs over **interface 5**. Its HID class descriptor
announces a 32-byte report descriptor. A host MUST select interface 5 when
the platform exposes interface numbers. The audio and MIDI interfaces are
independent of this protocol.

### 2.2 Reports

Every report in both directions is exactly **129 bytes**:
- the host sent 198 reports, all 129 bytes;
- the device sent 3187 reports, all 129 bytes [E1 statistics].

The first byte is the report ID:

| Direction | Report ID | HID report type |
|---|---|---|
| host → device | `0x02` | output |
| device → host | `0x01` | input |

A host MUST send 129-byte output reports with report ID `0x02`. It MUST
accept input reports with report ID `0x01` and MUST ignore any other ID.

### 2.3 Host-to-device delivery

Interface 5 has no OUT endpoint, so output reports travel as HID class
`SET_REPORT` control transfers:
- bmRequestType `0x21`, bRequest `0x09`;
- wValue `0x0202` (output report, ID 2);
- wIndex `5`;
- 129 data bytes.

Cortex Control sent all its reports this way: 198 in E1, 130 in E3.
**Every one of these transfers completed with status -32 (EPIPE): the device
stalled the transfer** [E1 statistics, E3 statistics]. The device nevertheless acted on each of them.
Every request that expects a reply got one, e.g.
[E1 0.000 → ResetCommsBuffers] was answered at
[E1 0.011 ← ResetCommsBuffers].

On Linux, `write(2)` to the hidraw node returns `EPIPE` in this case.

A host MUST treat a stalled `SET_REPORT` to this device as a delivered
report, and MUST NOT resend it. Any other transfer error is a real failure.

### 2.4 Device-to-host delivery

Input reports arrive as interrupt IN transfers on endpoint 0x81, one report
per transfer [E1 statistics].

### 2.5 Sharing the device with another host

Whether a client can run next to Cortex Control on the same device is
untested. The evidence shows these risks:

- **Colliding request IDs.** Cortex Control numbers its requests from 1 and
  starts again at 1 after it connects (Section 5.2). A second host counting
  from 1 as well would produce replies that both hosts take for their own.
- **Resets.** Cortex Control opens every session with `ResetCommsBuffers`
  (Section 6.1). What that does to another host's session is unknown.
- **Shared input.** On Linux, several processes can open the same hidraw
  node, and each receives every input report. Every reply and push reaches
  every reader.

A client:
- SHOULD draw its request IDs from a base far above Cortex Control's range
  (for example from 2³² upwards);
- MUST tolerate replies and echoes it didn't ask for;
- SHOULD offer a way to release the device on request, so Cortex Control can
  be used without the two overlapping.

## 3. Framing

### 3.1 Report layout

| Offset | Size | Field |
|---|---|---|
| 0 | 1 | report ID (Section 2.2) |
| 1 | 1 | data length `L`, 0 to 126 |
| 2 | 1 | flags |
| 3 | `L` | frame data |
| 3+`L` | 126−`L` | padding |

Padding was zero in every report of either direction [E1 statistics].
- A host MUST send zero padding.
- A receiver MUST ignore padding.
- A receiver MUST reject a report whose `L` exceeds 126.

### 3.2 Flags

| Bit | Meaning |
|---|---|
| `0x40` | FIRST: this report starts a frame |
| `0x80` | LAST: this report ends a frame |

Observed combinations [E1 statistics]:

| Flags | Use | Device reports | Host reports |
|---|---|---|---|
| `0xc0` | the whole frame in one report | 1170 | 194 |
| `0x40` | first of several | 183 | 1 |
| `0x00` | continuation | 1651 | 2 |
| `0x80` | last of several | 183 | 1 |

Every report flagged `0x40` or `0x00` carried exactly 126 data bytes. Only
the last report of a frame is short.

- A sender MUST fill every report but the last.
- A receiver MUST start a new frame on FIRST, discarding any incomplete one.
- A receiver MUST discard a continuation or LAST report that arrives without
  a preceding FIRST.
- Frames in one direction never interleaved.

### 3.3 Frame layout

A frame is the concatenation of the data of its reports, FIRST through LAST.
Its last 8 bytes are the **trailer**, and everything before them is the
**payload**.

| Trailer bytes | Field |
|---|---|
| 0–3 | message type, unsigned 32-bit little-endian (Section 4) |
| 4 | encrypted flag: 1 if the payload is encrypted, else 0 |
| 5 | gzip flag: 1 if the payload is gzip-compressed, else 0 |
| 6–7 | host: always zero. Device: arbitrary values. |

Evidence for the flags [E1 statistics]:
- **Byte 4** was 1 on exactly the `License` and `CloudLogin` frames (both
  directions, 6 frames), and 0 on all others.
- **Byte 5** was 1 on exactly the 5 frames whose payload starts with the gzip
  magic `1f 8b`, and 0 on all others.
- **Bytes 6–7** were zero on all 195 host frames. Device frames show many
  different values, even for consecutive frames of the same type
  (e.g. [E1 2.861 ← File] `a0b5`, [E1 2.956 ← File] `13b6`).

A receiver MUST ignore trailer bytes 6–7. A host MUST send them as zero, and
MUST send bytes 4 and 5 as zero unless it really encrypts or compresses.

### 3.4 Payload

- If the gzip flag is set, the payload is a gzip stream. The receiver MUST
  inflate it before decoding. The device's streams start with
  `1f 8b 08 00 00 00 00 00 04 03` (deflate, no file name, zero timestamp,
  "fastest" flag, Unix) [E1 2.835 ← File, 3.131 ← ModelPreset,
  3.282 ← RecallPreset].
- The (inflated) payload is the protobuf encoding of the message type named
  by the trailer.
- If the encrypted flag is set, the payload can't be decoded. A receiver MUST
  NOT attempt to decode it, and MUST skip the frame without failing.
- A host has no reason to send compressed or encrypted frames. Every
  operation in this document uses plain frames.

Frame-level compression is separate from compressed fields inside messages.
`ModelRepoMessage.model_repo_payload` carries its own gzip stream inside an
uncompressed frame [E1 1.983 ← ModelRepo]. Such fields are the client's
business, not the framing layer's.

### 3.5 Frame size

- The largest frame observed was 508 reports, 64 008 data bytes
  [E1 1.983 ← ModelRepo].
- Other large frames: 213 reports [E1 3.131 ← ModelPreset] and 95 reports
  [E1 2.835 ← File].
- A receiver MUST accept frames of at least 64 KiB, and SHOULD cap frames at
  a limit well above that (1 MiB is ample) to protect against corrupt input.

### 3.6 Encoding a host frame

1. Encode the message, giving the payload.
2. Append the trailer: the message type as u32 little-endian, then four zero
   bytes.
3. Split the result into chunks of 126 bytes; the last chunk may be shorter.
4. Emit one report per chunk:
   - `0x02`, then the chunk length, then the flags (`0x40` on the first chunk,
     `0x80` on the last, both on a single chunk);
   - then the chunk;
   - then zero padding to 129 bytes.

[`../testdata/grid-model-params-multireport.json`](../testdata/grid-model-params-multireport.json)
is a four-report host frame encoded this way by Cortex Control.

## 4. Message registry

The trailer's message type is a value of `CortexMessageType.Enum`
[S CortexMessageType]. Value N with enum name `X` means the payload is a
`XMessage`. All 72 named types from 1 (`Grid`) to 72 (`RemoteControl`) have
a message of exactly that name in `ProductionAutomation.proto`.
- `Undefined` (0) and `NumberOfMessageTypes` (73) are not messages.
- A receiver MUST skip frames with a type outside 1–72, or one it doesn't
  implement, without failing.

Types this document uses:

| N | Message | Role here |
|---|---|---|
| 1 | `GridMessage` | grid edits, echoes, meter pushes |
| 2 | `SetlistPositionMessage` | loaded preset, preset recall |
| 3 | `IOSettingsMessage` | I/O state |
| 4 | `FileMessage` | library listings (connect only) |
| 5 | `IOMeterMessage` | I/O meter subscription and pushes |
| 9 | `GeneralSettingsMessage` | global settings |
| 10 | `VersionMessage` | identity, version handshake |
| 13 | `SceneMessage` | active scene |
| 15 | `RecallPresetMessage` | live preset content |
| 17 | `MasterVolumeMessage` | master volume |
| 21 | `UndoRedoMessage` | undo history (reply noise) |
| 26 | `CPULoadMessage` | CPU load subscription and pushes |
| 32 | `KeepAliveMessage` | keepalive |
| 33 | `GlobalTempoMessage` | tempo, metronome pushes |
| 34 | `PresetDirtyMessage` | unsaved-changes flag |
| 37 | `GridModelMeterMessage` | grid meter subscription |
| 49 | `ConnectionMessage` | connect and disconnect |
| 51 | `ModelRepoMessage` | model repository (connect only) |
| 52 | `ResetCommsBuffersMessage` | session start |
| 71 | `ModelPresetMessage` | model presets (pushes) |

Types the schema defines and Section 11 asks about:
- 53 `SuspendConnectionMessage`
- 72 `RemoteControlMessage`

## 5. Message conventions

### 5.1 Action

Most messages carry `action` [S MessageAction.Enum]: `CREATE` = 0,
`UPDATE` = 1, `DELETE` = 2, `READ` = 3. The field is a plain proto3 enum, so
`CREATE` is never written on the wire.

| Action | Observed use |
|---|---|
| `READ` | host asks for current state, e.g. [E1 2.342 → Scene] |
| `UPDATE` | host changes something, e.g. [E1 22.565 → Scene]. The device reports state, e.g. [E1 3.288 ← Scene]. |
| `CREATE` (absent) | host subscribes to pushes, e.g. [E1 2.212 → CPULoad], [E1 5.176 → GridModelMeter] |
| `DELETE` | host unsubscribes or removes, e.g. [E1 102.437 → CPULoad], [E1 56.143 → Grid] |

### 5.2 Request IDs

Most messages have an optional `request_id` (uint64) [S, every message used
here].

**Host side:**
- Cortex Control set a `request_id` on every write and subscription, e.g.
  [E1 17.209 → Grid] carries 10.
- It set none on the `READ` burst during connect [E1 2.222–2.352].
- `KeepAliveMessage` carried an explicit `request_id` of 0 every time
  [E1 1.001 → KeepAlive].
- Cortex Control numbered requests 1, 2, 3 before connecting
  [E1 0.000, 0.513, 0.538]. It started again at 1 after `Connection`
  `connected:true` [E1 2.212 → CPULoad], then counted upwards without reuse
  (up to 55 at [E1 102.437]).

**Device side:**
- A reply to a request that carries a `request_id` repeats it
  [E1 17.232 ← Grid], [E1 22.570 ← Scene], [E1 2.218 ← CPULoad].
- **Every push caused by such a request carries the same `request_id`.** A
  scene switch's parameter deltas [E1 22.638–22.642 ← Grid] all carry 14. A
  preset recall's `UndoRedo`, `RecallPreset`, `Grid`, `Scene`,
  `RecentsFavorites` and `SetlistPosition` messages [E1 64.120–65.249] all
  carry 45.
- Replies to `READ`s without a `request_id` carry none
  [E1 3.287 ← SetlistPosition].
- Pushes not caused by a request carry none, e.g. [E1 11.277 ← PresetDirty].
  That includes every message reporting a change made on the unit itself
  (Section 8.1). In E4, not a single device message after the connect phase
  carried a `request_id`.
- **A client tells its own changes from changes made elsewhere by the
  `request_id`.** An echo of its write carries that write's `request_id`. A
  change made on the unit carries none.
- A host announcement without a `request_id` got a reply with an explicit
  `request_id` 0 [E2 disable 0.010 ← Version].
- `ResetCommsBuffersMessage` is the exception: its reply repeats the
  `session_id`, not the `request_id` (Section 6.1).

**A client:**
- MUST give every write a fresh, nonzero `request_id`, unique within the
  session.
- MUST correlate replies by message type and `request_id`.
- SHOULD treat every device message carrying a request's `request_id` as part
  of that request's outcome.
- For a `READ`, MAY either set a `request_id` and match it, or send none and
  take the next device message of that type.
- The device answered `READ`s that carried a `request_id` with a message
  repeating it [E2 disable 11.578 ← SetlistPosition, 11.584 ← Scene], so a
  client SHOULD set one.

### 5.3 Field presence

The schemas are proto3. Scalars marked `optional` have explicit presence;
the rest don't [S].
- `PresetDirtyMessage.is_dirty` and `SceneBypass.bypass` have no presence, so
  absent means false. `PresetDirty` pushes with no `is_dirty`
  [E1 11.277 ← PresetDirty] report a clean preset.
- `SceneBypass{}` means "not bypassed" [E1 11.139 → Grid].
- A client MUST encode coordinates explicitly in writes, even when they are
  0: `Bypass.row`, `ColBypass.column`, `Chain.row`, `Model.column`,
  `Param.index`. This is how every captured write did it.

### 5.4 How the device acknowledges a grid write

The two Cortex Control captures show one pattern for `Grid` writes:

1. `UndoRedo` `UPDATE` carrying the write's `request_id` and the new
   `undo_frames` [E3 12.402 ← UndoRedo].
2. A `Grid` `UPDATE` echoing the written change, with the same `request_id`
   [E3 12.403 ← Grid].
3. Later, without `request_id`, a `PresetDirty` push
   [E3 12.514 ← PresetDirty]:
   - `is_dirty:true` when the live preset now differs from the stored one;
   - `is_dirty` absent (clean) when the write brought it back to the stored
     state [E3 14.216 ← PresetDirty, 21.719 ←, 24.962 ←].

[E3 12.376–14.216] is a complete example: bypass on, then off again.

Within a run of writes to the same parameter (a dragged control):
- `UndoRedo` came only for the first write of the run [E3 23.274, 24.151].
- The `PresetDirty` push came once, after the run [E3 24.047].

**Echoes are not guaranteed per write.**
- In E3, each of the swept writes 12–26 was echoed with its own `request_id`,
  5–20 ms later [E3 23.232–24.336].
- In E1, writes 25–33 sent 25–35 ms apart produced one echo, of 33
  [E1 41.273–41.654]. Requests 34–39 likewise produced one echo, of 39
  [E1 44.962 ← Grid].
- A bypass write that changed nothing got no echo at all
  [E2 output 11.663 → Grid] (Section 9.3).

Changes made on the unit produce the same `UndoRedo`, `Grid`, `PresetDirty`
shape without `request_id`, or sometimes only `Grid` and `PresetDirty`
(Section 8.1).

A client MUST NOT require an echo, an `UndoRedo` or a `PresetDirty` per
write. It MAY treat an echo carrying its `request_id` as confirmation. When
no echo arrives, it SHOULD confirm by reading state.

## 6. Session lifecycle

### 6.1 Cortex Control's connect sequence

Exactly as observed [E1 0.000–6.024]:

| t (s) | Direction | Message | Notes |
|---|---|---|---|
| 0.000 | → | `ResetCommsBuffers` `request_id:1`, `session_id` | 32 random hex digits |
| 0.011 | ← | `ResetCommsBuffers` `session_id` | same `session_id`, no `request_id` |
| 0.025 | → | `Version` `READ` | no `request_id` |
| 0.502 | ← | `Version` `UPDATE` | the device identity (Section 7.1) |
| 0.502 | ← | `Version` `READ` | the device asks for the host's version |
| 0.513 | → | `Version` `UPDATE` `request_id:2` `cortex_control_version:"4.2.0"` | |
| 0.522 | ← | `Version` `UPDATE` `request_id:2` `cortex_control_version_valid:true` | |
| 0.538 | → | `CPULoad` `DELETE` `request_id:3` | clears an old subscription |
| 0.543 | → | `Connection` `connected:false` | |
| 1.001 | → | first `KeepAlive` | then about every second (Section 6.4) |
| 1.126 | → | `Connection` `connected:true` | |
| 1.131 | → | `ModelRepo` `READ` | reply at 1.983, 508 reports |
| 2.001 | → | `ModuleStats` `READ` | |
| 2.212 | → | `CPULoad` (`CREATE`) `request_id:1` | subscription; reply at 2.218 |
| 2.217 | → | `License` | encrypted |
| 2.222–2.352 | → | 27 `READ`s, 5 ms apart | `UndoRedo`, `IOSettings`, `GeneralSettings`, `ShowGigView`, `Mode`, `GlobalEQ`, `MasterVolume`, `File` with `omit_factory_content:true`, `ModelPreset`, `CloudProduct`, `RecentsFavorites` ×6, `CompilerInhibitedModules`, `RecallPreset`, `NewModels`, `PinnedModels`, `DefaultParameters`, `GlobalTempo`, `SetlistPosition`, `PresetDirty`, `Scene`, `BulkOperation`, `Updater` |
| 2.228–3.289 | ← | the replies | last: `Scene`, `BulkOperation`, `Updater` |
| 5.176–5.195 | → | `GridModelMeter` (`CREATE`) rows 0–3, `column:-1`, `request_id` 2–5. Then `IOMeter` (`CREATE`) `request_id:6`. | meter subscriptions |
| 6.005 | → | `SystemTimeSync` `request_id:7` `ms_since_epoch` | |
| 6.009 | → | `CloudLogin` | encrypted |

### 6.2 A shorter sequence the device also accepted

Four sessions of the qcbypass tool [E2] used a different sequence, and the
device accepted it:
1. `ResetCommsBuffers` (answered after 1–8 ms).
2. `Version` `UPDATE` `cortex_control_version:"4.2.0"`, without a
   `request_id` and before the device had asked. The device answered with
   `cortex_control_version_valid:true` [E2 disable 0.010 ← Version].
3. `ModelRepo` `READ`.
4. `Connection` `connected:true`.
5. 22 `READ`s 5 ms apart, including `File` **without**
   `omit_factory_content` and an unencrypted `License` `READ`.
6. A `KeepAlive` every 5 s.

Writes and reads then worked [E2 disable 13.333 → Grid, 13.353 ← Grid].

Asking for `File` without `omit_factory_content` made the device stream the
whole factory library: 601 `File` messages in one session against 42 for
Cortex Control. Replies to later requests queued behind it:
- a `Version` `READ` sent at 2.134 s was answered at 5.354 s;
- a `SetlistPosition` `READ` sent at 5.359 s was answered at 11.575 s
  [E2 disable].

The unencrypted `License` `READ` was answered with an encrypted frame
[E2 disable 5.520 ← License].

### 6.3 Client connect sequence

A client MUST connect in Cortex Control's order (Section 6.1), one step at a
time, sending nothing but `KeepAlive` while it waits for a step's reply:
1. `ResetCommsBuffers` with a fresh random `session_id` (32 lower-case hex
   digits) and wait for the reply repeating it. On timeout it MAY retry with
   a new `session_id`.
2. `Version` `READ`, and wait for the identity (`Version` `UPDATE`, about
   0.45 s, without `request_id`) [E6 cc 0.009 →, 0.454 ←].
3. When the device sends its own `Version` `READ`, answer it with the
   announcement `Version` `UPDATE` `cortex_control_version:"4.2.0"` and a
   `request_id`, and wait for `cortex_control_version_valid`. It SHOULD treat
   `false` or a missing reply as a failed connection.
4. `CPULoad` `DELETE`, `Connection` `connected:false`, about 0.6 s later
   `Connection` `connected:true` (field present). Start `KeepAlive`s
   (Section 6.4).
5. `ModelRepo` `READ`, and wait for its reply (about 0.85 s, multi-report).
6. `ModuleStats` `READ` (the reply may be skipped), then Cortex Control's
   `READ` burst from Section 6.1, without `License`, `CloudLogin`,
   `CloudProduct` and the `File` and `RecentsFavorites` listings, and the
   state reads it needs (Section 7).

A client SHOULD NOT:
- request `File` listings, or if it does, MUST set `omit_factory_content:true`;
- send `License`, `CloudLogin` or `CloudProduct` messages;
- subscribe to meters it doesn't display (Section 8).

**Hardware results (E6).** This sequence connected every time, in about
2.3 s to complete state [E6 cc, cc-id1, cc-readids]. Two other orders failed
the same way: the device answered `ResetCommsBuffers`, an unsolicited version
announcement and the identity `Version` `READ`, then **never answered any
other request** for 10 s, although `KeepAlive`s kept flowing and every report
was "delivered" (stalled, Section 2.3) [E6 minimal, burst]:
- the announcement first, then `Connection` `connected:true`, then the
  identity `Version` `READ` and the state `READ`s immediately after it;
- the same followed by the full `READ` burst.

Both failing orders sent requests while the device was still producing the
identity, and neither answered the device's own `Version` `READ` before
continuing. Which of the waits in steps 2 to 5 the device strictly needs was
not isolated. A client that shortens the sequence MUST prove it on hardware.

`READ`s were answered with or without `request_id`, and with `request_id`s
from 2^32 upwards [E6 cc-readids]. A `READ` reply without a `request_id`
(the identity, and every reply to a `READ` sent without one) matches the
request by type.

### 6.4 Keepalive

- Cortex Control sent `KeepAlive` `action:UPDATE` `request_id:0` every
  1.020 s: 100 messages, gaps between 1.014 and 1.025 s [E1]. After its cloud
  login it added `is_online:true` [E1 6.100 → KeepAlive].
- The device never replied to a `KeepAlive`.
- qcbypass sessions sending one every 5 s ran for up to about 20 s without
  trouble [E2].
- `KeepAliveMessage.timeout` exists [S] but was never sent, and the device's
  idle timeout is unknown.
- A client MUST send `KeepAlive` `action:UPDATE` at least every 5 s, and
  SHOULD send it every second as Cortex Control does.

### 6.5 Disconnect

Cortex Control, the same in all four captures [E1 102.421–102.839,
E3 59.157–59.579, E4 49.149–49.491, E5 17.311–17.688]:
1. `IOMeter` `DELETE`.
2. `GridModelMeter` `DELETE` row -1 column -1, in E1 after a `DELETE` for
   its selected block (row 2, column 7).
3. `CPULoad` `DELETE`.
4. `Connection` `connected:false`, echoed by the device 11–15 ms later.
5. 0.4 s later, `Connection` `request_id:0` `connected:false` once more.

qcbypass sessions sent only `Connection` `connected:false` and closed the
device [E2 output 12.250]. The next session connected normally.

A client:
- SHOULD remove its meter subscriptions, then send `Connection`
  `connected:false` with the field present, wait up to about 0.5 s for the
  echo, and stop sending `KeepAlive`s.
- MUST start every new session with `ResetCommsBuffers`.

## 7. Reading device state

### 7.1 Identity: `VersionMessage`

The device's `Version` `UPDATE` [E1 0.502 ← Version] fills, among others:
- `linux_kernel_version`, `zenos_git_hash`, `zenwireless_fw_version`,
  `uboot_version`, `app_fw_version`, `bootloader_fw_version`;
- `device_serial_number`, `comms_version`;
- `device_type` (`QC`), `is_ess`, `custom_name`, `mac_address`;
- `zencoder_fw_app`, `zencoder_fw_bootloader`, `cloud_endpoint`.

On this unit:
- `zenos_git_hash` was `"4.2.0"`, the CorOS release.
- `app_fw_version` was a four-character value that does not name the release.

A client that checks the CorOS release MUST use `zenos_git_hash`. A client
SHOULD NOT log `device_serial_number` or `mac_address`.

Right after the identity, the device sends a `Version` with `action:READ`
and nothing else [E1 0.502 ← Version, E2 disable 5.355 ← Version]. Cortex
Control answered it with its announcement. A client that announced
beforehand (Section 6.3) MAY ignore it: the qcbypass sessions did, without
consequence.

### 7.2 Loaded preset: `SetlistPositionMessage`

`READ` returns `UPDATE` with:
- `folder_key`: the setlist's path on the device, e.g. `/media/p4/Presets/…`;
- `position`: zero-based slot;
- `is_factory`: bool.

[E1 3.287 ← SetlistPosition]

### 7.3 Active scene: `SceneMessage`

`READ` returns `UPDATE` `selected_scene` [E1 3.288 ← Scene].
- Scenes are numbered 0–7 and shown as A–H on the unit.
- The unit was on its last scene: `selected_scene:7` there, and H in the
  owner's UI.

### 7.4 Unsaved changes: `PresetDirtyMessage`

`READ` returns `UPDATE` with `is_dirty` [E1 3.287 ← PresetDirty]. Absent
means false (Section 5.3). The device also pushes this message after edits
(Section 8).

### 7.5 Live preset: `RecallPresetMessage`

`READ` returns `UPDATE` with `preset`, a `BinaryPreset` holding the live,
possibly unsaved, preset [E1 3.282 ← RecallPreset]. The frame is gzip-flagged
(27 reports). The full presets observed [E1 3.282, 65.246, 70.320] were laid
out **positionally**, without the coordinate fields that writes use:

- `chains`:
  - 4 entries, index = row 0–3; `Chain.row` absent.
  - Each holds `in_portid` and `out_portid`, values of
    `IOPorts.InputPortId` and `IOPorts.OutputPortId` [S].
  - Each holds `models`: 8 entries, index = column 0–7; `Model.column`
    absent. `hash` 0 marks an empty slot; any other value identifies the
    block model.
  - Each holds `input_control` and `output_control`: one `Model` each. In
    every chain observed, `input_control` had `hash` 28000 and
    `output_control` had `hash` 23000.
- `Param` entries inside models and controls are positional too:
  `Param.index` absent, list index = parameter index. `param_values` holds one
  value per scene when `scene_mode` is true, otherwise a single value.
- `bypass`: 4 entries (rows). Each has 8 `colBypass` entries (columns). Each
  of those has 8 `sceneBypass` entries (scenes 0–7) plus `sceneMode`.
- Each row's `output_control` had five parameters. Parameter 2 was 0 in every
  row of every observed preset (Section 9.7).

A client MUST read a coordinate from the field when present, otherwise from
the list position.

### 7.6 I/O settings: `IOSettingsMessage`

`READ` returns `UPDATE` with `settings` (`PortSettings`) plus
`xlr1_2_linked` and `out3_4_linked` [E1 2.242 ← IOSettings]:
- `in_port`: `InputPortSettings` with `input_port_id`, `level`,
  `input_zmode`, `input_type`, `ground_lift`, `plugged`. **There is no mute
  field for inputs** [S InputPortSettings].
- `out_port`: `OutputPortSettings` with `output_port_id`, `level`,
  `ground_lift`, `mute`, `plugged`. Every output reported `mute:false`.
- `hp_port`, `usb_port`, `exp_port`.

### 7.7 Other reads

These were all answered during the connect burst [E1 2.228–3.289]:
- `GeneralSettings`, e.g. `scene_block_bypass`, `midi_over_usb`;
- `Mode`;
- `MasterVolume` (`volume`, `engaged`);
- `GlobalTempo`.

A client MAY read them. Nothing in this document depends on them.

### 7.8 The model catalogue: `ModelRepoMessage`

The device describes every block model it knows: its name, its parameters,
their ranges, units and labels. Cortex Control reads it on every connect.

Request `ModelRepo` `READ`; the reply is `ModelRepo` `UPDATE` with
`model_repo_payload` [E1 1.131 → ModelRepo, 1.983 ← ModelRepo]. The payload
is a gzip stream holding a tar archive with one file, `ModelRepo.xml`: about
64 KB compressed, 725 KB as XML. A client MUST cap what it decompresses
(8 MiB is ample).

**Structure** [E1 1.983 ← ModelRepo]: `<Models>` holds 33 `<Category id name>`,
those hold 651 `<Model id name …>`, those hold 4865 `<Parameter …>`.
- `Model.id` is the model's `hash` (Section 7.5). IDs are unique. `tm` names
  the product it is based on, and may be empty.
- A model's `<Parameter>` elements are in parameter index order, counting from
  0, including those of every `type`.
- **Clones.** A model with a `clones` attribute (202 of them, most cabinets)
  starts from the parameters of the model with that ID, and lists only what
  differs. Each of its `<Parameter>` elements with a `replaces` attribute, a
  decimal index, takes the place of the whole parameter at that index; one
  without `replaces` is appended. Every `replaces` of a clone is such an index
  within its base, no base is itself a clone, and a replacement always repeats
  the range, curve and labels of what it replaces. A clone whose base is
  missing, is a clone or doesn't have the index has no known parameters. In a model
  without `clones`, `replaces` means something else (names, for models that
  supersede older ones): ignore it.
- With clones resolved this way, every full model in E1, E3, E4 and E5
  carried exactly **one parameter more** than the catalogue lists (336 models
  of 34 kinds, two of them clones). What that last one is isn't known.
- A model may hold other elements, such as `<Padding>`; ignore them, and
  attributes not listed here.

**`<Parameter>` attributes.** All are strings; all but `name` and `type` may
be missing.

| Attribute | Meaning |
|---|---|
| `name` | shown name, such as `THRESHOLD`; not unique within a model (215 models repeat one) |
| `type` | the control drawn for it: `float`, `switch`, `rotarySwitch`, `comboBox`, `fader`, … A `string` or `empty` parameter, and a meter (`grMeter`, `meter`), is not a value to set |
| `min`, `max` | the real range, as a number or the name of a constant |
| `skew` | the exponent of the curve, a number, sometimes with spaces around it, or a name; missing, empty or `LIN_SKEW` means 1, and `LOG_SKEW` means 0.3 [E12] |
| `defaultValue` | the real default; with `xValues` it is the wire value instead |
| `units` | `dB`, `Hz`, `ms`, `%`, …; may be empty or have spaces around it |
| `steps`, `stepNames` | the number of positions, and for a selector their comma-separated labels. Where there are labels, their number always equals `steps` (755 parameters) |
| `min_string`, `mid_string`, `max_string` | shown instead of the number at that end or the middle, such as `OFF` |
| `showAsInteger` | `true`: shown without decimals |
| `hidden` | `true`: not shown to the user |
| `dynamic` | `true`: a selector whose labels depend on the preset (20 parameters, all choosing a sidechain source). See below |
| `xValues`, `yValues` | the curve as points: wire values and the real values they stand for |

**From wire value to real value.** A parameter travels as `v` in 0..1
(Section 9.4). With `min`, `max` and skew `s`:

    real = min + (max - min) * v^(1/s)
    v    = ((real - min) / (max - min))^s

- Checked against every float value of every model in the captures: all lie in
  0..1, and for 75 of 81 distinct values with `s` other than 1 the real value
  comes out round to at most three decimals, as do 239 of 241 with `s` = 1.
  Values equal to the catalogue's default come out as the default in 127
  cases.
- Confirmed by the owner on the unit [E8]: `THRESHOLD` of model 16003 has
  `min` -90, `max` 0, `skew` 0.6, and shows -63 dB at the wire value 0.486.
  The formula gives 0.4856.
- `LOG_SKEW` is 0.3: the FREQ of an envelope filter, from 20 to 10000 Hz with
  that skew, shows 1010 Hz at the wire value 0.5 [E12], and the formula gives
  1010.1 with 0.3. (A skew of 0.29998 would give 1010 exactly.)
- A selector with `n` labels stands at label `k` (from 0) at `v = k/(n-1)`
  (42 of 42 captured values).
- A parameter with `dynamic="true"` lists 45 labels, but they are not the ones
  that count: the device sends a list of its own (Section 7.9). In the
  catalogue it has neither labels nor a known scale.
- With `xValues` and `yValues`, interpolate linearly between the points. This
  follows from the attributes alone; no captured value proves it, so a client
  MUST say so.
- The device accepts and keeps any value in between: it does not snap to
  `steps` [E1 41.273 → Grid, 41.654 ← Grid].

**Named constants.** Some ranges name a constant whose value the catalogue
does not tell. These follow from evidence:

| Constants | Values | Because |
|---|---|---|
| `MIN_EQ_DB`, `MAX_EQ_DB` | -12, 12 | default 0 dB is stored as 0.5; 241 steps; nearly every stored value is then a multiple of 0.1 dB |
| `MIN_MIXER_DB`, `MAX_MIXER_DB` | -40, 12 | read on the unit by the owner for a row's output level [E9]; default 0 dB is stored as 0.7692308 = 40/52. At the lowest position the unit shows "off" |
| `MIN_CABSIM_DB`, `MAX_CABSIM_DB` | -40, 6 | read on the unit by the owner for the LEVEL of a cabinet [E9]; the stored default 0.4999999 is then 0.000 dB with its skew, 4.9594844 |
| `MIN_FXLOOP_OUT_GAIN_DB`, `MAX_FXLOOP_OUT_GAIN_DB` | -40, 0 | read on the unit by the owner for the level of a send [E9]. At the lowest position the unit shows "OFF" |
| `MIN_FXLOOP_IN_GAIN_DB`, `MAX_FXLOOP_IN_GAIN_DB` | -40, 12 | read on the unit by the owner for the level of a return [E9]. At the lowest position the unit shows "OFF" |
| `MIN_TEMPO`, `MAX_TEMPO` | 40, 240 | 201 steps; stored 0.4 is then 120 BPM |
| `MIN_EQ_FREQ`, `MAX_EQ_FREQ` | 20, 20000 | its skew, 0.17722914651016206, puts the middle exactly 400 above the lower end for this range |

`MIN_`/`MAX_INPUT_TRIM` are unknown. A client MUST
NOT guess: such a parameter, and any with a constant not listed here, has no
known scale and only its wire value.

### 7.9 Sources a selector offers: `Param.dynamic_steps`

For a parameter the catalogue marks `dynamic` (Section 7.8), which chooses a
sidechain source, the device lists what can be chosen in the preset as it is
now, in the `Param` itself:
- `dynamic_steps`: the names, in order, such as `Off`, `Follow Input`,
  `Input 1`, `Return 1/2`, `USB input 5`, then the blocks that can be a source,
  by their names;
- `dynamic_metadata`: one entry per name; empty, or for a block its place as
  `R1 C5`: row 1–4 and column 1–8, so wire row 0 and column 4. Two blocks of
  one name differ only here. A block is not offered itself: the list of the
  one at wire row 1, column 3 had no `R2 C4`;
- `dynamic_icons`: one entry per name, of no use to a client.

**Value.** Entry `k` of `n`, from 0, is the wire value `k/(n-1)`. All ten
sources chosen in E11, in a list of 22, were sent as `k/21`
[E11 7.386–38.955 → Grid], and echoed.

**When the list comes:**
- with the live preset, for every such parameter in it
  [E1 3.264 ← RecallPreset, E5 11.898 ←];
- with a block that has one, when it is added, in the block's own `Grid` and
  once more in a `Grid` with that parameter alone [E11 27.559, 27.637 ←];
- for the blocks already there, when another block is added or removed, by the
  host [E1 35.762, 56.706 ←] or on the unit [E4 40.067, 44.146 ←];
- with the echo of some of the writes to it [E11 7.417, 31.746 ←].

A `Param` without `dynamic_steps` leaves the list as it was. Such a `Grid` may
carry the value along with the list; a client applies both together, for the
value means a position in that list. What the device does to the value of a
selector whose source is removed, or moves within the list, was not
observed: a client MUST take the value and the list only as the device last
sent them.

A value means nothing without the list it was made for. When a list arrives
that differs from the one held, and not with a value for every scene the
parameter keeps one for, the client MUST NOT keep the other scenes' values:
it reads the live preset anew (Section 7.5), as for any message it can't
apply.

**Writing during a change.** After a block is added or removed on the unit,
the new lists came 0.57 s after the `UndoRedo` that announced the change
[E4 39.498 ← UndoRedo, 40.067 ← Grid]. A source written in between is a
position in a list that is about to change. A client that must be sure checks,
once any such list would have arrived, that the value still stands for the
source it meant.

## 8. Pushes

The device sends these without being asked at that moment. A client MUST
tolerate all of them and MAY ignore any of them.

| Message | When | Evidence |
|---|---|---|
| `GlobalTempo` `metronome_status` | continuously, with or without subscriptions | [E1 1.984 ←], 16 times in [E2 disable] |
| `Grid` `update_type:METER_UPDATE` | about 10 per second, **only after** a `GridModelMeter` subscription. Carries `input_control` parameter 2 per row as a level. | from 5.2 s in [E1]; none in [E2] (no subscription) |
| `IOMeter` | about 10 per second while there is signal, only after an `IOMeter` subscription | [E1 60.292–61.092 ←, 73.692–75.295 ←] |
| `CPULoad` | periodically after a `CPULoad` subscription | 101 in [E1] |
| `Grid` with `input_control` `sidechain_source_flag` | after grid changes, without `request_id` | [E1 22.742 ←, 35.765 ←] |
| `PresetDirty` | 30–670 ms after an edit (or the last of a run), without `request_id` | [E1 11.277 ←, 17.352 ←, 83.399 ←], [E3 24.962 ←, 32.833 ←] |
| `ModelPreset` | after block changes | [E1 35.866 ←] |
| `File`, `RecentsFavorites`, `CloudProduct` | during and after connect | [E1 2.265–3.263 ←] |

Meter subscriptions:
- **Subscribe** with the message's default action (`CREATE`, so `action`
  absent). For `GridModelMeter`, `row` r and `column:-1` covers a whole row
  [E1 5.176 →].
- **Unsubscribe** with `action:DELETE`. `GridModelMeter` row -1 column -1
  removes every grid meter [E1 102.432 →].
- Without subscriptions the device sends no meter traffic [E2].

### 8.1 Changes made on the unit

In E4 and E5, Cortex Control was connected but idle: after connecting it
sent only `KeepAlive`, `SystemTimeSync` and `CloudLogin`. Meanwhile the owner
operated the unit directly. **The device pushed every change it made, all without
`request_id`**, in the same shapes as the replies to host writes (Section 9):

| Change on the unit | What the device pushed | Evidence |
|---|---|---|
| block bypass (two shapes) | `Grid` `UPDATE` `bypass{row 3, colBypass{column 7, sceneBypass{…}}}`, then `PresetDirty`, with no `UndoRedo`. Once instead: `UndoRedo`, then `Grid`, then `PresetDirty`. The evidence doesn't show what decides the shape. | [E4 10.659 ←, 10.772 ←, 12.166 ←, 12.277 ←]; [E4 22.288–22.415 ←] |
| scene switch | `Scene` `UPDATE` `selected_scene` N. Within about 80 ms, `Grid` `UPDATE`s with only the values that differ in the new scene (here: parameters of row 0 columns 3 and 4, and the bypass of row 0 column 4). Then a `Grid` with each row's `input_control` `sidechain_source_flag`. The device pushes the scene's differences, not a full preset. | [E4 16.086–16.265 ←, 17.794–17.935 ←] |
| row output mute and unmute | `UndoRedo`, then `Grid` `UPDATE` `chains{row 3, output_control{params{index 2, float_value 1}}}`, then `PresetDirty` `is_dirty:true`. Later the same with value 0, and a clean `PresetDirty`. This confirms 1 = muted independently of Cortex Control. | [E4 27.410–28.034 ←]; [E4 29.957–30.576 ←] |
| block added (row 2, column 6) | `UndoRedo`. Then `Grid` `UPDATE` with the complete model (hash 16005, every parameter) and that cell's `bypass` entries. Then a `Grid` with parameter metadata (`dynamic_steps`), a sidechain update, and `PresetDirty`. | [E4 39.498 ←, 40.066–40.071 ←] |
| preset switch (position 0 → 1 → 0 in one setlist) | `UndoRedo`. About 1.1–1.2 s later: `RecallPreset` `UPDATE` with the complete new preset (gzip-flagged), a `Grid` with row 0's `out_portid`, `Scene` `UPDATE` with the preset's default scene, `RecentsFavorites` (`DELETE` plus add of the recalled preset), `SetlistPosition` `UPDATE` with `folder_key`, `position` and `is_factory:false`, then a sidechain update. No `PresetDirty` push followed. The same shape as a host-requested recall (Section 9.2). | [E5 7.493 ←, 8.690–8.694 ←]; [E5 10.946 ←, 12.013–12.017 ←] |
| block removed (row 2, column 6) | `UndoRedo`, then `Grid` `DELETE` `chains{row 2, models{column 6}}`. Then `Grid` updates clearing the cell's parameters and resetting its bypass to `sceneBypass{}`, a sidechain update, and `PresetDirty`. | [E4 43.583 ←, 44.145–44.151 ←] |

Every kind of change made on the unit that was tried arrived as a push:
preset, scene, bypass, row output mute, block add and block removal.
Parameter values arrived as part of scene switches. A direct parameter edit
on the unit (turning a knob) was not captured, but is pushed: the client of a
running session had the new value without reading the preset anew [E10]. A client can track these
kinds of change from pushes alone, without polling.

A client that tracks state SHOULD:
- apply these pushes to its copy of the live preset;
- re-read the state (Section 7) after a reconnect, and whenever a push
  arrives that it can't apply.

## 9. Operations

Each operation lists the request a client sends, then what the device did.
Unless stated otherwise:
- the request uses `action:UPDATE` and a fresh `request_id`;
- the device's replies carry the same `request_id`.

### 9.1 Switch scene

**Confirmed on hardware with this repository's client [E7 scene]:** echoed
5 ms after the write, read back as the new scene.

Request: `Scene` `UPDATE` `selected_scene` N (0–7) [E1 22.565 →, 26.420 →].

Device:
- echoes the `Scene` within 5 ms [E1 22.570 ←];
- pushes `Grid` messages with the new scene's values for every scene-mode
  parameter and every bypass that differs [E1 22.638–22.642 ←];
- then pushes a `Grid` sidechain flag update without `request_id`
  [E1 22.742 ←].

A scene switch on the unit produces the same `Scene` and `Grid` pushes,
without `request_id` (Section 8.1).

Cortex Control sent a `GridModelMeter` `DELETE` for its selected block first.
That is a UI detail a client doesn't need.

### 9.2 Recall a preset

Request: `SetlistPosition` `UPDATE` with `folder_key` (setlist path),
`position` (zero-based) and `is_factory:false`, all present
[E1 64.103 →, 69.265 →].

Device (all carrying the `request_id`, [E1 64.120–65.249]):
- `UndoRedo` (17 ms);
- `RecallPreset` `UPDATE` with the new live preset, gzip-flagged (about
  1.1 s);
- a `Grid` update of row 0's `out_portid`;
- `Scene` `UPDATE` with the preset's default scene;
- `RecentsFavorites` (`DELETE` and add of the recalled preset);
- the `SetlistPosition` echo.

Then, without `request_id`: a `Grid` sidechain update and a `PresetDirty`
push reporting a clean preset [E1 65.254 ←].

The preset before the first recall had unsaved changes
([E1 3.287 ← PresetDirty] `is_dirty:true`), and the device recalled without
asking. Whether unsaved changes survive a recall was not checked. A client
SHOULD check `PresetDirty` first and let its user decide.

A preset switch on the unit produces the same pushes without `request_id`,
and without the trailing `PresetDirty` (Section 8.1).

Recalling a factory preset (`is_factory:true`) was not observed.

### 9.3 Bypass or enable a block

**Confirmed on hardware with this repository's client [E7 bypass]:** echoed
23–40 ms after the write, with `request_id`s from 2^32 and from 1 alike,
followed by the `PresetDirty` push.

Request: `Grid` `UPDATE` with
`preset{bypass{row R, colBypass{column C, sceneBypass{bypass B}}}}`
[E1 17.209 →, E2 disable 13.333 →]:
- exactly one `SceneBypass` and no scene index;
- `B` true bypasses the block, false (field absent) enables it.

Device, following the pattern of Section 5.4:
- `UndoRedo` and an echo of the write, both with the `request_id`, 20–30 ms
  later [E1 72.827 ←, 72.830 ←], [E3 12.402 ←, 12.403 ←];
- 120–155 ms later, a `PresetDirty` push. `is_dirty:true` when the
  preset now differs from its stored version [E1 17.352 ←, E3 12.514 ←].
  Absent (clean) when the write restored the stored state
  [E1 11.277 ←, E2 enable 18.885 ←, E3 14.216 ←].
- **It echoes only when the bypass state actually changed.** Enabling an
  enabled block produced no echo [E2 output 11.663 →].

**Scope.** The block's column had `ColBypass.sceneMode:false`. One write then
changed all eight `sceneBypass` entries:
- [E2 disable]: read-backs before the write show all eight enabled
  (`req 5`), and all eight bypassed after it (`req 7`);
- [E2 enable]: the reverse.

What one write does when `sceneMode` is true was not observed.

### 9.4 Change a block parameter

Request: `Grid` `UPDATE` with
`preset{chains{row R, models{column C, params{index I,
param_values{float_value V}}}}}` [E1 41.273 →].

Device: acknowledges as in Section 5.4. In E1 it echoed only the final value
of a burst, about 120 ms after the last write [E1 41.654 ←]. In E3 it echoed
every write of a drag [E3 23.232–24.336].

The same request shape works for a row's `input_control`:
`preset{chains{row R, input_control{params{index I, param_values{…}}}}}`,
with no `hash` and no `column`. E3 swept row 2's `input_control` parameter 3
from about 0.46 down to 0 and up to about 0.53, then set it to exactly 0.5
[E3 23.232–24.933]. The preset became clean again at 0.5
[E3 24.962 ← PresetDirty], the value stored for row 2 in every preset read
in E1. What the parameter controls isn't established. This is
parameter-edit evidence only.

Which scenes a write affects for a parameter with `scene_mode:true` was not
observed.

### 9.5 Add a block

Request: `Grid` `UPDATE` with `preset{chains{row R, models{column C, hash H}}}`
[E1 35.208 →].

Device:
- `Grid` with the complete model, including every parameter's default
  [E1 35.761 ←];
- a second `Grid` with parameter metadata such as `dynamic_steps`
  [E1 35.764 ←];
- a sidechain update, then a `ModelPreset` push [E1 35.866 ←].

Cortex Control's preset browser adds a block with
`model_preset_to_load{…}` and `control_is_auditioning:true`
[E1 50.620 →]. A client doesn't need that.

### 9.6 Remove a block

Request: `Grid` **`DELETE`** with `preset{chains{row R, models{column C}}}`
[E1 56.143 →].

Device, about 0.56 s later:
- an echo of the `DELETE` [E1 56.705 ←];
- `Grid` updates clearing the cell's parameters and resetting its bypass to
  `sceneBypass{}` [E1 56.709 ←];
- a `chains{row R}` update [E1 56.710 ←];
- a sidechain update.

### 9.7 Mute or unmute a row's output

**Confirmed on hardware with this repository's client [E7 mute]:** echoed
25 ms after the write, and the unit showed the row output muted.

Request: `Grid` `UPDATE` with
`preset{chains{row R, output_control{params{index 2,
param_values{float_value V}}}}}`. The `output_control` model carries no
`hash` and no `column`. **V = 1 mutes, V = 0 unmutes.**

Evidence:
- In E3 the owner muted and then unmuted row 3's output in Cortex Control.
  That wrote V = 1 [E3 32.169 →], then V = 0 [E3 33.284 →].
- The dirty flag agrees: the preset became dirty after the 1
  [E3 32.833 ← PresetDirty] and clean again after the 0
  [E3 33.931 ← PresetDirty].
- Parameter 2 was 0 in every stored row (Section 7.5).
- E1 holds the same pair of writes [E1 82.768 →, 85.652 →].
- Muting and unmuting on the unit itself pushed the same values, 1 and then
  0 [E4 27.412 ←, 29.959 ←].

Device: acknowledges as in Section 5.4, with `UndoRedo` and an echo within
45 ms [E3 32.211 ←, 32.213 ←].

### 9.8 Switch a row input's noise gate

**Confirmed on hardware with this repository's client [E7 gate]:** V = 0
turned row 2's noise gate off on the unit, V = 1 back on; echoed 24 ms
after the write.

Request: `Grid` `UPDATE` with
`preset{chains{row R, input_control{params{index 1,
param_values{float_value V}}}}}`, with no `hash` and no `column`.

The owner disabled and then re-enabled the noise gate of row 2's input in
Cortex Control (owner's account). That wrote V = 0 [E3 18.649 →], then V = 1
[E3 21.087 →]. Each was acknowledged as in Section 5.4 [E3 18.671 ←,
18.674 ←, 21.110 ←, 21.112 ←].

**V = 1 enables the gate, V = 0 disables it:**
- the owner's order was disable, then enable;
- the preset became dirty after the 0 [E3 19.303 ← PresetDirty] and clean
  again after the 1 [E3 21.719 ← PresetDirty];
- every preset read in E1 stores 1 for row 2's `input_control` parameter 1
  (hash 28000), the gate the owner normally keeps on. Rows 0 and 1 store 0,
  consistent with their gates being off.

**There is no input mute.** On the Quad Cortex an input cannot be muted
directly (owner's account), and no capture shows one. A client that wants
to silence an input source mutes the output of the row the source runs
through (Section 9.7).

### 9.9 Meter subscriptions

See Section 8. A client that only tracks state SHOULD NOT subscribe. A client
that subscribes MUST unsubscribe before disconnecting.

## 10. Timing

| Exchange | Observed |
|---|---|
| `ResetCommsBuffers` reply | 1–11 ms [E1, E2] |
| version announcement reply | 2–9 ms |
| replies to Cortex Control's connect `READ`s | within about 1 s [E1 2.228–3.289] |
| the same with factory listings requested | up to 6.2 s [E2] |
| scene echo | 5 ms |
| bypass or row-output echo | 20–30 ms |
| parameter burst echo | about 120 ms after the last write |
| preset recall, full preset | about 1.1 s |
| block removal echo | about 0.56 s |

A client SHOULD:
- allow at least 10 s for replies during the first seconds of a session;
- allow at least 3 s for preset recall;
- allow at least 1 s for other replies.

## 11. Open questions

1. **Changes made on the unit (mostly answered).** E4 and E5 show that preset,
   scene, bypass, row output mute, block add and block removal changes made
   on the unit are pushed during a session, without `request_id`
   (Section 8.1). E10 adds parameters turned by hand. Only these kinds of change were observed. Still open:
   - other edits (routing, I/O settings, global settings);
   - why one bypass change on the unit came with an `UndoRedo` and others
     without one.
2. **Input noise gate.** Settled by [E7 gate] (Section 9.8).
3. **Other row control parameters.** `output_control` has five parameters
   and `input_control` five. Only output parameter 2 (mute) is settled, and
   input parameter 1 (noise gate). Output positions 0 and 1 look like
   level and pan, judging by their values. Input parameter 3 behaves like a
   control with default 0.5 [E3 23.232–24.962].
4. **Output port mute.** `OutputPortSettings.mute` exists and reads false.
   Writing it was not observed.
5. **Scene-mode semantics.** Bypass and parameter writes when `sceneMode` or
   `scene_mode` is true. Which scenes do they change?
6. **`SuspendConnectionMessage` (53):** fields `suspend` and a `reason` of
   `BACKUP`, `FACTORY_RESET` or `SETTINGS_RESET` [S]. Never sent in either
   capture. Cortex Control 4.2.0 offers no "pause" or "disconnect device"
   command (the owner checked). This message might let a host pause the
   connection without ending the session, which would be useful for handing
   the device to Cortex Control. Untested. Until then, a client can only end
   its session and release the device (Section 6.5).
7. **`RemoteControlMessage` (72):** carries `mouse`, `screenshot`,
   `graphics_tree`, `stomp_event` and `encoder_event` [S]. Never sent. It might
   simulate footswitch and encoder input, or capture the screen. Untested.
8. **`ModelPresetMessage` (71):** model (block) presets. Cortex Control reads
   the list at connect (213 reports, gzip). It sends `loaded_row` and
   `loaded_column` when a block is selected, and `DELETE` when it is
   deselected [E1 16.114 →, 18.872 →]. Not needed for the operations here.
9. **Keepalive timeout.** How long does the device wait without a
   `KeepAlive`, and what does it do then? What does
   `KeepAliveMessage.timeout` change?
10. **Connect sequence** (Section 6.3): which of Cortex Control's waits does
    the device strictly need? Answered in part: requests sent before the
    identity reply and without answering the device's `Version` `READ` are
    ignored [E6].
11. **The device's `Version` `READ`** (Section 7.1): answering it with the
    announcement is part of the only connect order that worked [E6]; whether
    the answer itself is required was not isolated.
12. **Catalogue constants** (Section 7.8): the values of the constants without
    one, and the parameter each model carries beyond its catalogue entry.
13. **Encryption:** how `License` and `CloudLogin` payloads are encrypted.
    Deliberately out of scope.

## 12. Evidence

| ID | Source | Notes |
|---|---|---|
| S | `../schema/descriptors.binpb` and the `.proto` renderings, recovered from Cortex Control 4.2.0 with `tools/qcschema` | message and field definitions |
| E1 | USB capture (Linux usbmon, pcap) of Cortex Control 4.2.0 driving the unit on CorOS 4.2.0, about 103 s, 2026-12-31 | The owner bypassed and enabled a block, switched scene G and back, added, edited and removed a block, recalled two presets back and forth, then edited and muted a row output. |
| E3 | second USB capture (Linux usbmon, pcap) of Cortex Control 4.2.0 on the same unit, 2026-12-31, one session of about 65 s | The owner bypassed and enabled a block, disabled and re-enabled the noise gate on row 2's input, dragged and reset another row 2 input control, muted and unmuted row 3's output, then disconnected. On-device changes made before the session aren't visible. |
| E4 | third USB capture (Linux usbmon, pcap) of the same unit, 2026-12-31, one Cortex Control session of about 49 s | Cortex Control connected and stayed idle (only `KeepAlive`, `SystemTimeSync` and `CloudLogin` after connecting). The owner operated the unit directly: toggled a block's bypass, switched scenes, muted and unmuted a row output, added and removed a block. |
| E5 | fourth USB capture (Linux usbmon, pcap) of the same unit, 2026-12-31, one Cortex Control session of about 18 s | Cortex Control connected and stayed idle. The owner switched presets on the unit, position 0 → 1 → 0 in one setlist. |
| E6 | `qc -trace` runs of this repository's client against the same unit, 2026-12-31/2027-01-01: `minimal`, `burst` (both failed, Section 6.3), and `cc` with default request IDs, with `-request-id-base 1` and with `-read-ids on` (all connected); one `qc watch` session tracking on-unit bypass toggles and scene switches | client behaviour on hardware |
| E7 | `qc -trace` write runs of this repository's client against the same unit, 2027-01-01: `scene G`/`H`, `bypass 2B/8 on`/`off` (also with `-request-id-base 1`), `mute 2B on`/`off`, `gate 2A off`/`on`, each confirmed on the unit's screen by the owner | client writes on hardware |
| E8 | the owner's use of the library against the same unit through the `quad-cortex` lexmechanic, 2027-01-01 | Parameter writes and preset switching worked. The threshold of a noise gate (model 16003) at 2A/4 shows -63 dB at the wire value 0.486. |
| E9 | the owner's reading of the unit's screen, 2027-01-01 | A row's output level goes from -40 dB, shown as "off", to +12 dB; the LEVEL of a cabinet from -40 to 6 dB. The level of an FX loop goes from -40 dB, shown as "OFF", to 0 dB for a send and to 12 dB for a return. |
| E10 | the owner's use of the library against the same unit through the `quad-cortex` lexmechanic, its daemon holding one session, 2027-01-01 | A gate's threshold read -63 dB, and -33.76 dB after the owner turned the knob on the unit. |
| E11 | fifth USB capture (Linux usbmon, pcap) of Cortex Control 4.2.0 on the same unit, 2027-01-01, begun during a session, about 47 s | The owner chose six sidechain sources for a compressor at wire row 1, column 3, removed it, added one of model 5034 in its place, chose four more, and removed it. |
| E12 | the owner's reading of the unit's screen, 2027-01-01 | The FREQ of an envelope filter shows 1010 Hz at the wire value 0.5, and 10 kHz at the highest position. The owner gave 50 Hz as the lowest; the catalogue says 20, and 50 for the default. |
| E2 | `-trace` logs of four qcbypass sessions against the same unit, 2026-12-31: `disable`, `enable`, a status check, and an `enable` on an enabled block (`output`) | device behaviour toward a non-Cortex-Control host |

The captures contain the unit's identity and the owner's library, so they are
not distributed. [`../testdata`](../testdata) holds the frames this document
relies on most, as fixtures, with personal data removed:
- real frames are copied verbatim;
- frames that needed placeholders are re-encoded and marked `re_encoded`.
