// Package hidraw opens a Quad Cortex through the Linux hidraw driver and
// provides the quadcortex.Transport the client needs.
//
// It is built on github.com/nerdwave-nick/nw-hidraw with
// StallIsDelivered set: the Quad Cortex stalls every output report after
// acting on it, so a write that fails with EPIPE counts as delivered
// (protocol.md 2.3).
//
// On systems other than Linux, Open and OpenPath return
// errors.ErrUnsupported.
package hidraw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	nwhidraw "github.com/nerdwave-nick/nw-hidraw"
)

// USB identification of the Quad Cortex (protocol.md 2.1).
const (
	VendorID  uint16 = 0x152a
	ProductID uint16 = 0x880a
	// Interface is the USB interface that carries the control protocol.
	Interface = 5
)

// reportSize is the size of every report, report ID included.
const reportSize = 129

// ErrNotFound means no Quad Cortex hidraw node was found.
var ErrNotFound = errors.New("hidraw: no Quad Cortex found")

// Transport is an open hidraw node of a Quad Cortex. It implements
// quadcortex.Transport and is safe for concurrent use.
type Transport struct {
	dev  *nwhidraw.Device
	path string
}

// Find returns the hidraw nodes that belong to a Quad Cortex's control
// interface, in path order. It only reads sysfs; it opens nothing.
func Find() ([]string, error) {
	infos, err := nwhidraw.Enumerate()
	if err != nil {
		return nil, err
	}
	return candidates(infos), nil
}

func candidates(infos []nwhidraw.Info) []string {
	var paths []string
	for _, in := range infos {
		if in.VendorID != VendorID || in.ProductID != ProductID {
			continue
		}
		if in.Interface != nil && *in.Interface != Interface {
			continue
		}
		paths = append(paths, in.Path)
	}
	return paths
}

// Open finds the Quad Cortex and opens it. It fails with ErrNotFound when
// there is none, and when there are several, asks for OpenPath.
func Open() (*Transport, error) {
	paths, err := Find()
	if err != nil {
		return nil, fmt.Errorf("hidraw: enumerate: %w", err)
	}
	path, err := choose(paths)
	if err != nil {
		return nil, err
	}
	return OpenPath(path)
}

func choose(paths []string) (string, error) {
	switch len(paths) {
	case 0:
		return "", ErrNotFound
	case 1:
		return paths[0], nil
	}
	return "", fmt.Errorf("hidraw: several Quad Cortex nodes (%s); choose one with OpenPath", strings.Join(paths, ", "))
}

// OpenPath opens the given hidraw node, e.g. "/dev/hidraw3", without
// checking what it is.
func OpenPath(path string) (*Transport, error) {
	dev, err := nwhidraw.Open(path, nwhidraw.Options{StallIsDelivered: true})
	if err != nil {
		return nil, fmt.Errorf("hidraw: open %s: %w", path, err)
	}
	return &Transport{dev: dev, path: path}, nil
}

// Path returns the node's path.
func (t *Transport) Path() string { return t.path }

// ReadReport returns the next input report, report ID first.
func (t *Transport) ReadReport(ctx context.Context) ([]byte, error) {
	return t.dev.ReadReport(ctx)
}

// WriteReport writes one output report, report ID first. A stalled
// transfer counts as delivered.
func (t *Transport) WriteReport(ctx context.Context, report []byte) error {
	if len(report) != reportSize {
		return fmt.Errorf("hidraw: report of %d bytes, want %d", len(report), reportSize)
	}
	n, err := t.dev.WriteReport(ctx, report)
	if err != nil {
		return err
	}
	if n != len(report) {
		return fmt.Errorf("hidraw: short write (%d of %d bytes): %w", n, len(report), io.ErrShortWrite)
	}
	return nil
}

// Close closes the node. Blocked reads and writes return an error.
func (t *Transport) Close() error { return t.dev.Close() }
