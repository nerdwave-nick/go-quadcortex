// Package quadcortex controls a Neural DSP Quad Cortex running CorOS 4.2.0
// over its USB control protocol.
//
// The module path names the CorOS release because the protocol is tied to
// it; the package is called quadcortex:
//
//	import (
//		quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
//		"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/hidraw"
//	)
//
// # Sessions
//
// Connect performs the handshake on a Transport (the hidraw package opens
// the unit on Linux), reads the unit's identity and state, and keeps the
// session alive until Close. Close Cortex Control first: whether the two can
// share the unit is untested.
//
// # State and events
//
// The Device keeps a copy of the device's state current from the device's
// own pushes, including changes made on the unit itself. State returns an
// immutable snapshot without I/O. Subscribe delivers typed events
// (SceneChanged, PresetChanged, BlockChanged, RowChanged, DirtyChanged) as
// the state changes, and Disconnected when the session ends. Each event
// carries an Origin that tells changes made by this client from changes made
// on the unit or by another host.
//
// # Operations
//
// SetScene, RecallPreset, SetBypass, SetParameter, SetOutputMuted,
// SetNoiseGate, AddBlock and RemoveBlock each return once the device has
// acknowledged the change. The device doesn't echo every write; without an
// echo the Device reads the state back to decide. Errors wrap the sentinels
// of this package (ErrNotAcknowledged, ErrUnconfirmedWrite, ErrInvalid, ...)
// in an *OpError.
//
// # The catalogue
//
// Parameters are numbered and their values run from 0 to 1. Device.Catalogue
// returns what the unit itself knows about its block models: names, ranges,
// units and labels. A ParamInfo converts between wire values and real ones,
// where the scale is known. What a parameter that chooses a sidechain source
// offers depends on the preset and is part of the state: Param.Sources.
//
// # Limits
//
// There is no input mute: the Quad Cortex can't mute an input directly. To
// silence a source, mute the output of the row it runs through.
//
// The protocol is not published by Neural DSP; this package follows the
// specification in docs/protocol.md, which was written from observation.
// Operations that rest on weaker evidence say so in their documentation.
package quadcortex
