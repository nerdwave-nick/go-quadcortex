package quadcortex

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Grid dimensions.
const (
	NumRows    = 4
	NumColumns = 8
	NumScenes  = 8
)

// Scene is one of the eight scenes of a preset, A to H (wire values 0-7).
type Scene uint8

// The scenes.
const (
	SceneA Scene = iota
	SceneB
	SceneC
	SceneD
	SceneE
	SceneF
	SceneG
	SceneH
)

// Valid reports whether s is one of A to H.
func (s Scene) Valid() bool { return s < NumScenes }

// String returns "A" to "H".
func (s Scene) String() string {
	if !s.Valid() {
		return fmt.Sprintf("Scene(%d)", uint8(s))
	}
	return string(rune('A' + s))
}

// ParseScene parses a scene letter, A to H, in either case.
func ParseScene(s string) (Scene, error) {
	if len(s) == 1 {
		c := s[0] | 0x20 // lower case
		if c >= 'a' && c <= 'h' {
			return Scene(c - 'a'), nil
		}
	}
	return 0, invalidf("scene %q: want a letter A to H", s)
}

// Row is a grid row. Users know the rows as 1A, 1B, 2A and 2B (wire rows
// 0-3).
type Row uint8

// The rows.
const (
	Row1A Row = iota
	Row1B
	Row2A
	Row2B
)

var rowNames = [NumRows]string{"1A", "1B", "2A", "2B"}

// Valid reports whether r is one of the four rows.
func (r Row) Valid() bool { return r < NumRows }

// String returns "1A", "1B", "2A" or "2B".
func (r Row) String() string {
	if !r.Valid() {
		return fmt.Sprintf("Row(%d)", uint8(r))
	}
	return rowNames[r]
}

// ParseRow parses "1A", "1B", "2A" or "2B", in either case.
func ParseRow(s string) (Row, error) {
	for i, n := range rowNames {
		if strings.EqualFold(s, n) {
			return Row(i), nil
		}
	}
	return 0, invalidf("row %q: want 1A, 1B, 2A or 2B", s)
}

// Column is a grid column, 0 to 7. Users see the columns numbered 1 to 8,
// which is what String and ParseColumn use.
type Column uint8

// Valid reports whether c is 0 to 7.
func (c Column) Valid() bool { return c < NumColumns }

// String returns the user-facing column number, "1" to "8".
func (c Column) String() string {
	if !c.Valid() {
		return fmt.Sprintf("Column(%d)", uint8(c))
	}
	return strconv.Itoa(int(c) + 1)
}

// ParseColumn parses a user-facing column number, "1" to "8".
func ParseColumn(s string) (Column, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > NumColumns {
		return 0, invalidf("column %q: want 1 to 8", s)
	}
	return Column(n - 1), nil
}

// Cell is one slot of the grid.
type Cell struct {
	Row    Row
	Column Column
}

// Valid reports whether the cell lies on the grid.
func (c Cell) Valid() bool { return c.Row.Valid() && c.Column.Valid() }

// String returns the user-facing form, e.g. "2B/8".
func (c Cell) String() string { return c.Row.String() + "/" + c.Column.String() }

// ParseCell parses the user-facing form "<row>/<column>", e.g. "2B/8" for
// row 2B, column 8 (wire row 3, column 7).
func ParseCell(s string) (Cell, error) {
	row, col, ok := strings.Cut(s, "/")
	if !ok {
		return Cell{}, invalidf("cell %q: want <row>/<column>, e.g. 2B/8", s)
	}
	r, err := ParseRow(row)
	if err != nil {
		return Cell{}, err
	}
	c, err := ParseColumn(col)
	if err != nil {
		return Cell{}, err
	}
	return Cell{Row: r, Column: c}, nil
}

// PresetRef names a preset by its place in a setlist.
type PresetRef struct {
	// Setlist is the setlist's path on the device, e.g.
	// "/media/p4/Presets/My Presets".
	Setlist string
	// Position is the zero-based slot in the setlist.
	Position int
	// Factory marks a factory preset.
	Factory bool
}

// Valid reports whether the reference can be sent to the device.
func (p PresetRef) Valid() bool {
	return p.Setlist != "" && p.Position >= 0 && p.Position <= math.MaxUint32
}

// String returns e.g. `"/media/p4/Presets/My Presets" #3`, with a
// " (factory)" suffix for factory presets. The position is zero-based.
func (p PresetRef) String() string {
	s := strconv.Quote(p.Setlist) + " #" + strconv.Itoa(p.Position)
	if p.Factory {
		s += " (factory)"
	}
	return s
}

// ModelID identifies a block model. The device calls it the model's hash;
// 0 marks an empty slot.
type ModelID uint32

// Origin says who caused a change (protocol.md 5.2).
type Origin uint8

const (
	// OriginUnit is a change the device reported without a request ID:
	// made on the unit itself (or a side effect the device doesn't
	// attribute to a request).
	OriginUnit Origin = iota
	// OriginClient is a change caused by a request of this Device.
	OriginClient
	// OriginOtherHost is a change caused by a request this Device didn't
	// send, e.g. from Cortex Control on the same USB connection.
	OriginOtherHost
)

// String returns "unit", "client" or "other-host".
func (o Origin) String() string {
	switch o {
	case OriginUnit:
		return "unit"
	case OriginClient:
		return "client"
	case OriginOtherHost:
		return "other-host"
	}
	return fmt.Sprintf("Origin(%d)", uint8(o))
}
