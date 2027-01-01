package quadcortex

import (
	"errors"
	"fmt"
	"strings"
)

// Errors returned by a Device. Test for them with errors.Is; an error may
// match more than one, e.g. a write interrupted by a canceled context matches
// both context.Canceled and ErrUnconfirmedWrite.
var (
	// ErrClosed means the Device was closed by its user.
	ErrClosed = errors.New("quadcortex: device closed")

	// ErrDisconnected means the session ended without Close: the device
	// was unplugged, the transport failed, or the device stopped answering.
	ErrDisconnected = errors.New("quadcortex: device disconnected")

	// ErrTimeout means the device did not answer a request in time.
	ErrTimeout = errors.New("quadcortex: no reply from device")

	// ErrRejected means the device refused the connection, e.g. because it
	// didn't accept the announced version.
	ErrRejected = errors.New("quadcortex: connection rejected by device")

	// ErrNotAcknowledged means a write got no acknowledgement within its
	// timeout and reading the state back showed the change was not made.
	ErrNotAcknowledged = errors.New("quadcortex: write not acknowledged")

	// ErrUnconfirmedWrite means a write may have reached the device, but
	// whether it took effect is unknown. Do not retry blindly: read the
	// state first.
	ErrUnconfirmedWrite = errors.New("quadcortex: write outcome unknown")

	// ErrCatalogue means the unit's model catalogue could not be parsed.
	ErrCatalogue = errors.New("quadcortex: malformed model catalogue")

	// ErrInvalid means an argument was rejected before anything was sent.
	ErrInvalid = errors.New("quadcortex: invalid argument")
)

// OpError describes a failed operation.
type OpError struct {
	// Op is the operation, e.g. "SetBypass".
	Op string
	// RequestID is the request ID of the request involved, or 0 if none
	// was sent.
	RequestID uint64
	// Err is the cause; it wraps one of the package's sentinel errors or a
	// context or transport error.
	Err error
}

func (e *OpError) Error() string {
	if e.RequestID != 0 {
		return fmt.Sprintf("%s (request %d): %v", e.Op, e.RequestID, e.Err)
	}
	return fmt.Sprintf("%s: %v", e.Op, e.Err)
}

func (e *OpError) Unwrap() error { return e.Err }

// ConnectError says where Connect failed. Connect returns it inside an
// *OpError; errors.Is still finds the cause's sentinel (often ErrTimeout).
type ConnectError struct {
	// Step is the step that failed, e.g. "read RecallPreset".
	Step string
	// Completed lists the steps that succeeded before it, with how long
	// each took and what answered it.
	Completed []string
	Err       error
}

func (e *ConnectError) Error() string {
	done := "nothing"
	if len(e.Completed) > 0 {
		done = strings.Join(e.Completed, "; ")
	}
	return fmt.Sprintf("step %q failed: %v (completed before: %s)", e.Step, e.Err, done)
}

func (e *ConnectError) Unwrap() error { return e.Err }

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}
