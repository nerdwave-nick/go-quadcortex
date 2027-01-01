package quadcortex

import (
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
)

// Identity describes the connected unit, from its Version message
// (protocol.md 7.1). Serial number and MAC address are deliberately left out.
type Identity struct {
	// Release is the CorOS release, from zenos_git_hash, e.g. "4.2.0".
	Release string
	// DeviceType is the device type the unit reports, e.g. "QC".
	DeviceType string
	// Name is the unit's custom name, if set.
	Name string
}

// Release is the CorOS release this module implements.
const Release = "4.2.0"

// Supported reports whether the unit runs the CorOS release this module was
// written for. Other releases may work, but nothing guarantees it.
func (id Identity) Supported() bool { return id.Release == Release }

// State is a snapshot of the device's state. It is a value: it never changes
// after it was taken, and it is safe to share between goroutines.
type State struct {
	// Preset is the loaded preset's place.
	Preset PresetRef
	// PresetName is the live preset's name.
	PresetName string
	// Scene is the active scene.
	Scene Scene
	// Dirty reports unsaved changes to the live preset.
	Dirty bool

	grid *grid // shared between snapshots, never modified
}

// Block is a block in the grid, as stored in the live preset.
type Block struct {
	Cell  Cell
	Model ModelID
	// Bypassed reports whether the block is bypassed in the active scene.
	Bypassed bool
	// Bypass holds the bypass state per scene.
	Bypass [NumScenes]bool
	// BypassPerScene reports whether the column's bypass differs per scene
	// (the device's sceneMode). When false, all scenes share one state.
	BypassPerScene bool
	// Params lists the block's parameters known to the client, by index.
	Params []Param
}

// Param is one block parameter. Values are as the device reports them,
// usually normalized to 0..1; ParamInfo, from Device.Catalogue, turns them
// into what the user sees.
type Param struct {
	Index int
	// Value is the value in the active scene.
	Value float64
	// PerScene reports whether the parameter has one value per scene (the
	// device's scene_mode). When false, all entries of Values are equal.
	PerScene bool
	Values   [NumScenes]float64
}

// Block returns the block at c, or false if the slot is empty or c is not
// on the grid.
func (s State) Block(c Cell) (Block, bool) {
	if s.grid == nil || !c.Valid() {
		return Block{}, false
	}
	return s.grid.block(c, s.Scene)
}

// Blocks returns every block in the grid, row by row.
func (s State) Blocks() []Block {
	if s.grid == nil {
		return nil
	}
	var out []Block
	for r := range Row(NumRows) {
		for c := range Column(NumColumns) {
			if b, ok := s.grid.block(Cell{r, c}, s.Scene); ok {
				out = append(out, b)
			}
		}
	}
	return out
}

// OutputMuted reports whether row r's output is muted in the active scene
// (protocol.md 9.7).
func (s State) OutputMuted(r Row) bool {
	if s.grid == nil || !r.Valid() {
		return false
	}
	return s.grid[r].output.on(outputMuteParam, s.Scene)
}

// NoiseGate reports whether row r's input noise gate is on in the active
// scene (protocol.md 9.8; the polarity rests on the owner's account).
func (s State) NoiseGate(r Row) bool {
	if s.grid == nil || !r.Valid() {
		return false
	}
	return s.grid[r].input.on(noiseGateParam, s.Scene)
}

// Row control parameters (protocol.md 9.7, 9.8).
const (
	outputMuteParam = 2
	noiseGateParam  = 1
)

// maxParams bounds parameter indexes, as a guard against corrupt input.
const maxParams = 1024

// grid is the client's copy of the live preset's grid.
type grid [NumRows]rowData

type rowData struct {
	slots  [NumColumns]model
	bypass [NumColumns]bypass
	input  model
	output model
}

type model struct {
	id     ModelID
	params []param
}

type param struct {
	known     bool
	sceneMode bool
	values    [NumScenes]float64
}

type bypass struct {
	sceneMode bool
	scenes    [NumScenes]bool
}

func (g *grid) clone() *grid {
	c := new(grid)
	*c = *g
	for r := range c {
		row := &c[r]
		for i := range row.slots {
			row.slots[i] = row.slots[i].clone()
		}
		row.input = row.input.clone()
		row.output = row.output.clone()
	}
	return c
}

func (m model) clone() model {
	if m.params != nil {
		m.params = append([]param(nil), m.params...)
	}
	return m
}

func (m *model) on(index int, s Scene) bool {
	if index >= len(m.params) || !m.params[index].known {
		return false
	}
	return m.params[index].values[s] >= 0.5
}

func (m *model) value(index int, s Scene) (float64, bool) {
	if index < 0 || index >= len(m.params) || !m.params[index].known {
		return 0, false
	}
	return m.params[index].values[s], true
}

func (g *grid) block(c Cell, s Scene) (Block, bool) {
	m := &g[c.Row].slots[c.Column]
	if m.id == 0 {
		return Block{}, false
	}
	bp := g[c.Row].bypass[c.Column]
	b := Block{
		Cell:           c,
		Model:          m.id,
		Bypassed:       bp.scenes[s],
		Bypass:         bp.scenes,
		BypassPerScene: bp.sceneMode,
	}
	for i, p := range m.params {
		if p.known {
			b.Params = append(b.Params, Param{Index: i, Value: p.values[s], PerScene: p.sceneMode, Values: p.values})
		}
	}
	return b, true
}

// sameBlock compares the stored settings of a slot in two grids.
func sameBlock(a, b *grid, c Cell) bool {
	ma, mb := &a[c.Row].slots[c.Column], &b[c.Row].slots[c.Column]
	if ma.id != mb.id {
		return false
	}
	if ma.id == 0 {
		return true // both empty; bypass of an empty slot doesn't matter
	}
	if a[c.Row].bypass[c.Column] != b[c.Row].bypass[c.Column] || len(ma.params) != len(mb.params) {
		return false
	}
	for i := range ma.params {
		if ma.params[i] != mb.params[i] {
			return false
		}
	}
	return true
}

// deviceState is the mutable state a Device keeps. It is guarded by the
// Device's mutex; grid is copied on write so snapshots can share it.
type deviceState struct {
	preset PresetRef
	name   string
	scene  Scene
	dirty  bool
	grid   *grid
}

func (s *deviceState) snapshot() State {
	return State{Preset: s.preset, PresetName: s.name, Scene: s.scene, Dirty: s.dirty, grid: s.grid}
}

// applyInfo says how a device message relates to this client.
type applyInfo struct {
	origin Origin
	// readReply is set when the message answers one of this client's READs:
	// it reports state, it doesn't announce a change.
	readReply bool
}

type rowView struct{ muted, gate bool }

func (s *deviceState) rowViews() (v [NumRows]rowView) {
	st := s.snapshot()
	for r := range Row(NumRows) {
		v[r] = rowView{st.OutputMuted(r), st.NoiseGate(r)}
	}
	return v
}

// apply updates the state from one device message and returns the events it
// causes. ok is false when the message could not be applied, after which the
// state should be re-read from the device (protocol.md 8.1).
func (s *deviceState) apply(msg any, info applyInfo) (events []Event, ok bool) {
	rowsBefore := s.rowViews()
	defer func() {
		after := s.rowViews()
		for r := range Row(NumRows) {
			if after[r] != rowsBefore[r] {
				events = append(events, RowChanged{Row: r, OutputMuted: after[r].muted, NoiseGate: after[r].gate, Origin: info.origin})
			}
		}
	}()

	switch m := msg.(type) {
	case *pb.SceneMessage:
		if m.GetAction() != pb.MessageAction_UPDATE || m.SelectedScene == nil {
			return nil, true
		}
		if m.GetSelectedScene() >= NumScenes {
			return nil, false
		}
		sc := Scene(m.GetSelectedScene())
		if sc != s.scene {
			s.scene = sc
			events = append(events, SceneChanged{Scene: sc, Origin: info.origin})
		}
		return events, true

	case *pb.SetlistPositionMessage:
		if m.GetAction() != pb.MessageAction_UPDATE {
			return nil, true
		}
		ref := s.preset
		if m.FolderKey != nil {
			ref.Setlist = m.GetFolderKey()
		}
		if m.Position != nil {
			ref.Position = int(m.GetPosition())
		}
		if m.IsFactory != nil {
			ref.Factory = m.GetIsFactory()
		}
		changed := ref != s.preset
		s.preset = ref
		if changed || !info.readReply {
			events = append(events, PresetChanged{Preset: ref, Name: s.name, Origin: info.origin})
		}
		return events, true

	case *pb.PresetDirtyMessage:
		if m.GetAction() != pb.MessageAction_UPDATE {
			return nil, true
		}
		if d := m.GetIsDirty(); d != s.dirty {
			s.dirty = d
			events = append(events, DirtyChanged{Dirty: d})
		}
		return events, true

	case *pb.RecallPresetMessage:
		if m.GetAction() != pb.MessageAction_UPDATE || m.Preset == nil {
			return nil, true
		}
		g := new(grid)
		if !g.merge(m.Preset, 0, true) {
			return nil, false
		}
		old := s.grid
		s.grid = g
		s.name = m.Preset.GetName()
		return append(events, blockEvents(old, g, nil, s.scene, info.origin)...), true

	case *pb.GridMessage:
		if m.UpdateType != nil && m.GetUpdateType() == pb.GridMessage_METER_UPDATE {
			return nil, true // meter levels, not state
		}
		if m.Preset == nil {
			return nil, true
		}
		old := s.grid
		if old == nil {
			old = new(grid)
		}
		g := old.clone()
		var touched [NumRows][NumColumns]bool
		switch m.GetAction() {
		case pb.MessageAction_UPDATE:
			ok = g.mergeTracked(m.Preset, s.scene, &touched)
		case pb.MessageAction_DELETE:
			ok = g.delete(m.Preset, &touched)
		default:
			return nil, false
		}
		if !ok {
			return nil, false
		}
		s.grid = g
		return append(events, blockEvents(old, g, &touched, s.scene, info.origin)...), true
	}
	return nil, true
}

// blockEvents compares two grids, over the touched cells or all of them.
func blockEvents(old, now *grid, touched *[NumRows][NumColumns]bool, scene Scene, origin Origin) []Event {
	if old == nil {
		old = new(grid)
	}
	var events []Event
	for r := range Row(NumRows) {
		for c := range Column(NumColumns) {
			if touched != nil && !touched[r][c] {
				continue
			}
			cell := Cell{r, c}
			if sameBlock(old, now, cell) {
				continue
			}
			b, ok := now.block(cell, scene)
			events = append(events, BlockChanged{Cell: cell, Block: b, Empty: !ok, Origin: origin})
		}
	}
	return events
}

// index returns a coordinate from its field when present, else the list
// position (protocol.md 7.5).
func index(field *uint32, pos int) int {
	if field != nil {
		return int(min(*field, 1<<20))
	}
	return pos
}

// merge applies a full preset (full == true) or a delta to the grid.
func (g *grid) merge(p *pb.BinaryPreset, scene Scene, full bool) bool {
	return g.apply(p, scene, full, nil)
}

func (g *grid) mergeTracked(p *pb.BinaryPreset, scene Scene, touched *[NumRows][NumColumns]bool) bool {
	return g.apply(p, scene, false, touched)
}

func (g *grid) apply(p *pb.BinaryPreset, scene Scene, full bool, touched *[NumRows][NumColumns]bool) bool {
	for i, ch := range p.GetChains() {
		r := index(ch.Row, i)
		if r >= NumRows {
			return false
		}
		row := &g[r]
		for j, md := range ch.GetModels() {
			c := index(md.Column, j)
			if c >= NumColumns {
				return false
			}
			if !row.slots[c].merge(md, scene, full, false) {
				return false
			}
			if touched != nil {
				touched[r][c] = true
			}
		}
		if ic := ch.GetInputControl(); len(ic) > 0 && !row.input.merge(ic[0], scene, full, true) {
			return false
		}
		if oc := ch.GetOutputControl(); len(oc) > 0 && !row.output.merge(oc[0], scene, full, true) {
			return false
		}
	}
	for i, bp := range p.GetBypass() {
		r := index(bp.Row, i)
		if r >= NumRows {
			return false
		}
		for j, cb := range bp.GetColBypass() {
			c := index(cb.Column, j)
			if c >= NumColumns {
				return false
			}
			if !g[r].bypass[c].merge(cb, scene, full) {
				return false
			}
			if touched != nil {
				touched[r][c] = true
			}
		}
	}
	return true
}

// delete applies a Grid DELETE: chains{row, models{column}} empties slots
// (protocol.md 9.6). Other shapes aren't understood.
func (g *grid) delete(p *pb.BinaryPreset, touched *[NumRows][NumColumns]bool) bool {
	if len(p.GetBypass()) > 0 {
		return false
	}
	for i, ch := range p.GetChains() {
		r := index(ch.Row, i)
		if r >= NumRows || len(ch.GetInputControl()) > 0 || len(ch.GetOutputControl()) > 0 {
			return false
		}
		for j, md := range ch.GetModels() {
			c := index(md.Column, j)
			if c >= NumColumns {
				return false
			}
			g[r].slots[c] = model{}
			touched[r][c] = true
		}
	}
	return true
}

// merge applies one Model entry. A hash that differs from the slot's model
// puts a new model in the slot; hash 0 empties it. Without a hash, the
// parameters are merged into the slot's model. Parameter updates for an
// empty slot are ignored: the device sends them when it clears a removed
// block (protocol.md 8.1). Row controls (control == true) have no hash in
// writes and echoes, and always merge.
func (m *model) merge(src *pb.Model, scene Scene, full, control bool) bool {
	if src.Hash != nil && ModelID(src.GetHash()) != m.id {
		*m = model{id: ModelID(src.GetHash())}
	}
	if m.id == 0 && !control {
		return true
	}
	for k, sp := range src.GetParams() {
		idx := index(sp.Index, k)
		if idx >= maxParams {
			return false
		}
		if idx >= len(m.params) {
			m.params = append(m.params, make([]param, idx+1-len(m.params))...)
		}
		if !m.params[idx].merge(sp, scene, full) {
			return false
		}
	}
	return true
}

// merge applies one Param entry. One value is the value in the active scene
// for a per-scene parameter, otherwise the value in every scene; eight values
// are one per scene.
func (p *param) merge(src *pb.Param, scene Scene, full bool) bool {
	if src.SceneMode != nil {
		p.sceneMode = src.GetSceneMode()
	}
	vals := src.GetParamValues()
	switch len(vals) {
	case 0:
		return true
	case 1:
		v, ok := paramValue(vals[0])
		if !ok {
			return true
		}
		if p.sceneMode && !full {
			if !p.known {
				p.values = [NumScenes]float64{v, v, v, v, v, v, v, v}
			}
			p.values[scene] = v
		} else {
			for i := range p.values {
				p.values[i] = v
			}
		}
	case NumScenes:
		for i, pv := range vals {
			if v, ok := paramValue(pv); ok {
				p.values[i] = v
			}
		}
	default:
		return false
	}
	p.known = true
	return true
}

func paramValue(pv *pb.ParamValue) (float64, bool) {
	switch v := pv.GetValue().(type) {
	case *pb.ParamValue_FloatValue:
		return float64(v.FloatValue), true
	case *pb.ParamValue_IntValue:
		return float64(v.IntValue), true
	}
	return 0, false
}

// merge applies one ColBypass entry. One SceneBypass is the state in the
// active scene when the column's bypass is per scene, otherwise the state in
// every scene (protocol.md 9.3); eight are one per scene.
func (b *bypass) merge(src *pb.ColBypass, scene Scene, full bool) bool {
	if src.SceneMode != nil {
		b.sceneMode = src.GetSceneMode()
	}
	sb := src.GetSceneBypass()
	switch len(sb) {
	case 0:
	case 1:
		if b.sceneMode && !full {
			b.scenes[scene] = sb[0].GetBypass()
		} else {
			for i := range b.scenes {
				b.scenes[i] = sb[0].GetBypass()
			}
		}
	case NumScenes:
		for i, s := range sb {
			b.scenes[i] = s.GetBypass()
		}
	default:
		return false
	}
	return true
}
