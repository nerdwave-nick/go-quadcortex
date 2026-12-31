package hidraw

import (
	"errors"
	"slices"
	"strings"
	"testing"

	nwhidraw "github.com/nerdwave-nick/nw-hidraw"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
)

var _ quadcortex.Transport = (*Transport)(nil)

func iface(n int) *int { return &n }

func TestCandidates(t *testing.T) {
	infos := []nwhidraw.Info{
		{Path: "/dev/hidraw0", VendorID: 0x046d, ProductID: 0xc52b, Interface: iface(0)},
		{Path: "/dev/hidraw1", VendorID: VendorID, ProductID: ProductID, Interface: iface(3)},
		{Path: "/dev/hidraw2", VendorID: VendorID, ProductID: ProductID, Interface: iface(5)},
		{Path: "/dev/hidraw3", VendorID: VendorID, ProductID: 0x1234, Interface: iface(5)},
		{Path: "/dev/hidraw4", VendorID: VendorID, ProductID: ProductID}, // interface unknown
	}
	if got := candidates(infos); !slices.Equal(got, []string{"/dev/hidraw2", "/dev/hidraw4"}) {
		t.Errorf("candidates = %v", got)
	}
}

func TestChoose(t *testing.T) {
	if _, err := choose(nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("no nodes: %v", err)
	}
	if p, err := choose([]string{"/dev/hidraw2"}); err != nil || p != "/dev/hidraw2" {
		t.Errorf("one node: %q, %v", p, err)
	}
	if _, err := choose([]string{"/dev/hidraw2", "/dev/hidraw7"}); err == nil || !strings.Contains(err.Error(), "/dev/hidraw7") {
		t.Errorf("two nodes: %v", err)
	}
}

func TestOpenPathMissing(t *testing.T) {
	if _, err := OpenPath("/nonexistent/hidraw99"); err == nil {
		t.Error("OpenPath of a missing node succeeded")
	}
}
