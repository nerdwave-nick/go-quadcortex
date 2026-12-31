// Package fixture loads the protocol fixtures in the module's testdata
// directory (see testdata/README.md). It is meant for tests.
package fixture

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Direction of a fixture frame.
const (
	HostToDevice = "host_to_device"
	DeviceToHost = "device_to_host"
)

// Fixture is one frame from testdata.
type Fixture struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Evidence    string   `json:"evidence"`
	ReEncoded   bool     `json:"re_encoded"`
	Direction   string   `json:"direction"`
	ReportsHex  []string `json:"reports"`
	Trailer     struct {
		MessageType uint32 `json:"message_type"`
		Message     string `json:"message"`
		Encrypted   bool   `json:"encrypted"`
		Gzip        bool   `json:"gzip"`
		Opaque      string `json:"opaque"`
	} `json:"trailer"`
	PayloadHex  string `json:"payload_hex"`
	MessageText string `json:"message_text"`

	// Reports and Payload are ReportsHex and PayloadHex decoded.
	Reports [][]byte `json:"-"`
	Payload []byte   `json:"-"`
}

// Truncated reports whether MessageText was shortened (it ends in "…") and
// therefore can't be parsed.
func (f *Fixture) Truncated() bool { return strings.HasSuffix(f.MessageText, "…") }

// Dir returns the module's testdata directory.
func Dir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "testdata")
}

// All loads every fixture, sorted by name.
func All() ([]*Fixture, error) {
	paths, err := filepath.Glob(filepath.Join(Dir(), "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var out []*Fixture
	for _, p := range paths {
		f, err := loadFile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// Load loads the fixture with the given name (without ".json").
func Load(name string) (*Fixture, error) {
	return loadFile(filepath.Join(Dir(), name+".json"))
}

// MustLoad is Load that panics on error.
func MustLoad(name string) *Fixture {
	f, err := Load(name)
	if err != nil {
		panic(err)
	}
	return f
}

func loadFile(path string) (*Fixture, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f Fixture
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, h := range f.ReportsHex {
		r, err := hex.DecodeString(h)
		if err != nil {
			return nil, fmt.Errorf("%s: report %d: %w", path, i, err)
		}
		f.Reports = append(f.Reports, r)
	}
	if f.Payload, err = hex.DecodeString(f.PayloadHex); err != nil {
		return nil, fmt.Errorf("%s: payload: %w", path, err)
	}
	return &f, nil
}
