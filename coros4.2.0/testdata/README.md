# Protocol fixtures (CorOS 4.2.0)

Frames for tests, taken from the evidence behind
[`../docs/protocol.md`](../docs/protocol.md) (the Cortex Control captures).
Each file is one frame:

```json
{
  "name": "grid-bypass-write",
  "description": "what the frame shows",
  "evidence": "where it came from (capture and time, or how it was made)",
  "re_encoded": false,
  "direction": "host_to_device | device_to_host",
  "reports": ["129-byte report as hex", "..."],
  "trailer": {
    "message_type": 1,
    "message": "cortex_protobuf_v2.GridMessage",
    "encrypted": false,
    "gzip": false,
    "opaque": "trailer bytes 6-7 as hex"
  },
  "payload_hex": "frame payload before any inflation",
  "message_text": "the decoded message in prototext (absent for encrypted frames)"
}
```

- `reports` are the bytes as transmitted, including the report ID and the
  zero padding.
- `re_encoded: false` frames are copied verbatim from the capture.
- `re_encoded: true` frames were rebuilt with the framing of Section 3.6,
  because the real frame contained personal data. The description says what
  was replaced. The trailer `opaque` bytes of a re-encoded device frame copy
  a value the device was seen sending.
- `message_text` is in prototext as printed by Go's `prototext` package. Its
  whitespace is not significant, so compare decoded messages structurally.

| Fixture | Covers |
|---|---|
| `reset-comms-request`, `reset-comms-reply` | session start, `session_id` echo without `request_id` |
| `version-announce`, `version-valid-reply` | version handshake |
| `keepalive`, `keepalive-online` | keepalive with explicit `request_id` 0 |
| `gridmodelmeter-subscribe` | subscription with the default `CREATE` action, negative column |
| `grid-bypass-write`, `grid-bypass-echo` | block bypass and its echo |
| `presetdirty-clean-push` | absent bool means false |
| `scene-update`, `scene-update-echo` | scene switch |
| `grid-model-params-multireport` | four-report host frame |
| `cpuload-reply-multireport` | two-report device frame |
| `grid-output-control-write` | row output mute (parameter 2 = 1) |
| `grid-input-control-write`, `undoredo-ack`, `grid-input-control-echo`, `presetdirty-dirty-push` | input noise-gate switch and the complete write acknowledgement: `UndoRedo`, echo, `PresetDirty` |
| `connection-false`, `connection-false-echo` | disconnect |
| `unit-scene-push`, `unit-bypass-push`, `unit-output-mute-push`, `unit-block-delete-push` | changes made on the unit, pushed without `request_id` |
| `unit-preset-switch-setlistposition-reencoded` | preset switch made on the unit (setlist path replaced) |
| `setlist-position-recall-reencoded` | preset recall (setlist name replaced) |
| `recallpreset-gzip-reencoded` | gzip flag, ten-report device frame (synthetic preset) |
| `license-encrypted-reencoded` | encrypted flag (payload zeroed) |
