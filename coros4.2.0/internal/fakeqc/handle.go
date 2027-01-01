package fakeqc

import (
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// MakePreset builds a full preset laid out positionally, as the device sends
// it (protocol.md 7.5). Every preset has the same occupied slots; seed
// varies the values:
//
//   - 1A/1 (row 0, column 0): model 4000+seed
//   - 1A/4: model 16005, parameter 1 has one value per scene
//   - 1A/5: model 2000, bypass per scene (bypassed in scenes B, D, F, H)
//   - 1B/3: model 18
//   - 2B/8 (row 3, column 7): model 7000, enabled
//
// Row controls: input_control 28000 with the noise gate (parameter 1) on in
// row 2A only, output_control 23000 with mute (parameter 2) off.
func MakePreset(name string, seed int) *pb.BinaryPreset {
	p := &pb.BinaryPreset{
		Name:         proto.String(name),
		Volume:       proto.Float32(1),
		Pan:          proto.Float32(0.5),
		DefaultScene: proto.Uint32(uint32(seed % 8)),
	}
	blocks := map[[2]int]uint32{{0, 0}: uint32(4000 + seed), {0, 3}: 16005, {0, 4}: 2000, {1, 2}: 18, {3, 7}: 7000}
	for r := range 4 {
		ch := &pb.Chain{InPortid: proto.Uint32(uint32(r)), OutPortid: proto.Uint32(uint32(r))}
		for c := range 8 {
			h, ok := blocks[[2]int{r, c}]
			if !ok {
				ch.Models = append(ch.Models, &pb.Model{Hash: proto.Uint32(0)})
				continue
			}
			m := &pb.Model{Hash: proto.Uint32(h)}
			for i := range 5 {
				v := float32((seed*7+r*5+c*3+i)%10) / 10
				m.Params = append(m.Params, positionalParam(v))
			}
			if r == 0 && c == 3 {
				pp := m.Params[1]
				pp.SceneMode = proto.Bool(true)
				pp.ParamValues = nil
				for s := range 8 {
					pp.ParamValues = append(pp.ParamValues, floatValue(float32(s)/8+float32(seed)/100))
				}
			}
			ch.Models = append(ch.Models, m)
		}
		gate := float32(0)
		if r == 2 {
			gate = 1
		}
		ch.InputControl = []*pb.Model{control(InputControlHash, 0.5, gate, 0, 0.5, 0.5)}
		ch.OutputControl = []*pb.Model{control(OutputControlHash, 0.8, 0.5, 0, 0, 0)}
		p.Chains = append(p.Chains, ch)

		bp := &pb.Bypass{}
		for c := range 8 {
			cb := &pb.ColBypass{SceneMode: proto.Bool(r == 0 && c == 4)}
			for s := range 8 {
				cb.SceneBypass = append(cb.SceneBypass, &pb.SceneBypass{Bypass: r == 0 && c == 4 && s%2 == 1})
			}
			bp.ColBypass = append(bp.ColBypass, cb)
		}
		p.Bypass = append(p.Bypass, bp)
	}
	return p
}

func floatValue(v float32) *pb.ParamValue {
	return &pb.ParamValue{Value: &pb.ParamValue_FloatValue{FloatValue: v}}
}

func positionalParam(v float32) *pb.Param {
	return &pb.Param{
		Expression:    proto.Int32(0),
		ExpressionMin: proto.Float32(0),
		ExpressionMax: proto.Float32(1),
		SceneMode:     proto.Bool(false),
		ParamValues:   []*pb.ParamValue{floatValue(v)},
	}
}

func control(hash uint32, values ...float32) *pb.Model {
	m := &pb.Model{Hash: proto.Uint32(hash)}
	for _, v := range values {
		m.Params = append(m.Params, positionalParam(v))
	}
	return m
}

// handle answers one host message. Callers hold u.mu.
func (u *Unit) handle(t wire.Type, m proto.Message) {
	rid, hasRID := wire.RequestID(m)
	action, _ := wire.Action(m)
	if time.Now().Before(u.busyUntil) {
		u.dropped = append(u.dropped, Message{Type: t, Msg: m})
		return
	}
	switch m := m.(type) {
	case *pb.ResetCommsBuffersMessage:
		if u.opts.NoResetReplies < 0 || u.resets < u.opts.NoResetReplies {
			u.resets++
			return
		}
		u.send(&pb.ResetCommsBuffersMessage{SessionId: m.SessionId})
		return
	case *pb.ConnectionMessage:
		if m.Connected != nil && !m.GetConnected() {
			u.connected = false
			u.send(&pb.ConnectionMessage{Connected: proto.Bool(false)})
		} else if m.GetConnected() {
			u.connected = true
		}
		return
	case *pb.KeepAliveMessage:
		return
	case *pb.VersionMessage:
		if action == pb.MessageAction_UPDATE {
			if u.opts.NoVersionReply {
				return
			}
			// An announcement without request_id is answered with an
			// explicit 0 (protocol.md 5.2).
			u.send(&pb.VersionMessage{
				Action:                    pb.MessageAction_UPDATE,
				RequestId:                 proto.Uint64(rid),
				CortexControlVersionValid: proto.Bool(!u.opts.RejectVersion),
			})
			return
		}
	}

	switch action {
	case pb.MessageAction_READ:
		if !u.opts.IgnoreReads {
			u.read(t, rid, hasRID)
		}
	case pb.MessageAction_UPDATE, pb.MessageAction_DELETE:
		if u.opts.IgnoreWrites {
			return
		}
		switch m := m.(type) {
		case *pb.SceneMessage:
			u.setScene(m.GetSelectedScene(), rid)
		case *pb.SetlistPositionMessage:
			u.recall(presetKey{m.GetFolderKey(), m.GetPosition(), m.GetIsFactory()}, rid)
		case *pb.GridMessage:
			if action == pb.MessageAction_DELETE {
				u.gridDelete(m, rid)
			} else {
				u.gridUpdate(m, rid)
			}
		}
	}
}

// read answers a READ. Replies repeat a request_id and carry none otherwise
// (protocol.md 5.2).
func (u *Unit) read(t wire.Type, rid uint64, hasRID bool) {
	var m proto.Message
	switch t {
	case wire.TypeVersion:
		// The identity carries no request_id, even when the READ did
		// (first hardware run), and the device then asks for the host's
		// version (protocol.md 7.1).
		identity := func() {
			u.send(proto.Clone(u.identity))
			u.send(&pb.VersionMessage{Action: pb.MessageAction_READ})
		}
		if d := u.opts.IdentityDelay; d > 0 {
			u.busyUntil = time.Now().Add(d)
			time.AfterFunc(d, func() {
				u.mu.Lock()
				defer u.mu.Unlock()
				identity()
			})
		} else {
			identity()
		}
		return
	case wire.TypeModelRepo:
		// One uncompressed frame, the payload a gzip stream of its own
		// (protocol.md 3.4, 7.8).
		repo := &pb.ModelRepoMessage{Action: pb.MessageAction_UPDATE, ModelRepoPayload: u.opts.ModelRepo}
		if repo.ModelRepoPayload == nil {
			repo.ModelRepoPayload = defaultCatalogue()
		} else if len(repo.ModelRepoPayload) == 0 {
			repo.ModelRepoPayload = nil
		}
		m = repo
	case wire.TypeSetlistPosition:
		m = u.position()
	case wire.TypeScene:
		m = &pb.SceneMessage{Action: pb.MessageAction_UPDATE, SelectedScene: proto.Uint32(u.scene)}
	case wire.TypePresetDirty:
		m = &pb.PresetDirtyMessage{Action: pb.MessageAction_UPDATE, IsDirty: u.dirty}
	case wire.TypeRecallPreset:
		m = &pb.RecallPresetMessage{Action: pb.MessageAction_UPDATE, Preset: proto.Clone(u.live).(*pb.BinaryPreset)}
	default:
		var err error
		if m, err = wire.NewMessage(t); err != nil {
			return
		}
		wire.SetAction(m, pb.MessageAction_UPDATE)
	}
	if hasRID {
		wire.SetRequestID(m, rid)
	}
	u.send(m)
}

// Dropped returns the requests the unit dropped while busy.
func (u *Unit) Dropped() []Message {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]Message(nil), u.dropped...)
}

func (u *Unit) position() *pb.SetlistPositionMessage {
	return &pb.SetlistPositionMessage{
		Action:    pb.MessageAction_UPDATE,
		FolderKey: proto.String(u.pos.folder),
		Position:  proto.Uint32(u.pos.position),
		IsFactory: proto.Bool(u.pos.factory),
	}
}

// withID sets request_id on m when rid is nonzero (a push carries none).
func withID[M proto.Message](m M, rid uint64) M {
	if rid != 0 {
		wire.SetRequestID(m, rid)
	}
	return m
}

func (u *Unit) acked(t wire.Type, rid uint64) bool {
	return rid == 0 || u.opts.DropAck == nil || !u.opts.DropAck(t, rid)
}

func (u *Unit) undo(rid uint64) *pb.UndoRedoMessage {
	return withID(&pb.UndoRedoMessage{Action: pb.MessageAction_UPDATE, UndoFrames: []int32{0, 5}}, rid)
}

// setScene switches scenes and pushes the new scene's differing values
// (protocol.md 9.1).
func (u *Unit) setScene(n uint32, rid uint64) {
	if n >= 8 {
		return
	}
	old := u.scene
	u.scene = n
	if u.acked(wire.TypeScene, rid) {
		u.send(withID(&pb.SceneMessage{Action: pb.MessageAction_UPDATE, SelectedScene: proto.Uint32(n)}, rid))
	}
	for r, ch := range u.live.Chains {
		for c, m := range ch.Models {
			for i, p := range m.Params {
				if p.GetSceneMode() && len(p.ParamValues) == 8 && !proto.Equal(p.ParamValues[old], p.ParamValues[n]) {
					u.send(withID(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{
						Row: proto.Uint32(uint32(r)),
						Models: []*pb.Model{{Column: proto.Uint32(uint32(c)), Params: []*pb.Param{{
							Index: proto.Uint32(uint32(i)), ParamValues: []*pb.ParamValue{proto.Clone(p.ParamValues[n]).(*pb.ParamValue)},
						}}}},
					}}}), rid))
				}
			}
		}
	}
	for r, bp := range u.live.Bypass {
		for c, cb := range bp.ColBypass {
			if cb.GetSceneMode() && cb.SceneBypass[old].GetBypass() != cb.SceneBypass[n].GetBypass() {
				u.send(withID(gridMsg(bypassPreset(r, c, cb.SceneBypass[n].GetBypass())), rid))
			}
		}
	}
	u.sidechain()
}

func gridMsg(p *pb.BinaryPreset) *pb.GridMessage {
	return &pb.GridMessage{Action: pb.MessageAction_UPDATE, Preset: p}
}

func bypassPreset(r, c int, b bool) *pb.BinaryPreset {
	return &pb.BinaryPreset{Bypass: []*pb.Bypass{{
		Row:       proto.Uint32(uint32(r)),
		ColBypass: []*pb.ColBypass{{Column: proto.Uint32(uint32(c)), SceneBypass: []*pb.SceneBypass{{Bypass: b}}}},
	}}}
}

// sidechain pushes the sidechain flag update that follows grid changes,
// without request_id (protocol.md 8).
func (u *Unit) sidechain() {
	p := &pb.BinaryPreset{}
	for r := range 4 {
		p.Chains = append(p.Chains, &pb.Chain{
			Row:          proto.Uint32(uint32(r)),
			InputControl: []*pb.Model{{SidechainSourceFlag: proto.Bool(false)}},
		})
	}
	u.send(gridMsg(p))
}

// recall loads a preset from the library (protocol.md 9.2).
func (u *Unit) recall(k presetKey, rid uint64) {
	p, ok := u.library[k]
	if !ok {
		return
	}
	if u.acked(wire.TypeSetlistPosition, rid) {
		u.send(u.undo(rid))
	}
	u.pos = k
	u.live = proto.Clone(p).(*pb.BinaryPreset)
	u.scene = u.live.GetDefaultScene()
	u.dirty = false
	u.send(withID(&pb.RecallPresetMessage{Action: pb.MessageAction_UPDATE, Preset: proto.Clone(u.live).(*pb.BinaryPreset)}, rid))
	u.send(withID(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(0), OutPortid: proto.Uint32(0)}}}), rid))
	u.send(withID(&pb.SceneMessage{Action: pb.MessageAction_UPDATE, SelectedScene: proto.Uint32(u.scene)}, rid))
	u.send(withID(&pb.RecentsFavoritesMessage{Action: pb.MessageAction_DELETE}, rid))
	if u.acked(wire.TypeSetlistPosition, rid) {
		u.send(withID(u.position(), rid))
	}
	u.sidechain()
	if rid != 0 {
		// A host-requested recall ends with a clean PresetDirty push; one
		// made on the unit doesn't (protocol.md 8.1, 9.2).
		u.send(&pb.PresetDirtyMessage{Action: pb.MessageAction_UPDATE})
	}
}

// gridUpdate applies a Grid UPDATE: bypass, parameters, row controls, or a
// new block.
func (u *Unit) gridUpdate(m *pb.GridMessage, rid uint64) {
	p := m.GetPreset()
	changed := false
	for _, bp := range p.GetBypass() {
		r := int(bp.GetRow())
		for _, cb := range bp.GetColBypass() {
			c := int(cb.GetColumn())
			if r >= 4 || c >= 8 || len(cb.SceneBypass) != 1 {
				continue
			}
			changed = u.setBypass(r, c, cb.SceneBypass[0].GetBypass()) || changed
		}
	}
	for _, ch := range p.GetChains() {
		r := int(ch.GetRow())
		if r >= 4 {
			continue
		}
		for _, md := range ch.GetModels() {
			c := int(md.GetColumn())
			if c >= 8 {
				continue
			}
			if md.Hash != nil {
				u.addBlock(r, c, md.GetHash(), rid)
				continue
			}
			target := u.live.Chains[r].Models[c]
			if target.GetHash() == 0 {
				continue
			}
			changed = u.setParams(target, md.Params) || changed
		}
		if len(ch.InputControl) > 0 {
			changed = u.setParams(u.live.Chains[r].InputControl[0], ch.InputControl[0].Params) || changed
		}
		if len(ch.OutputControl) > 0 {
			changed = u.setParams(u.live.Chains[r].OutputControl[0], ch.OutputControl[0].Params) || changed
		}
	}
	if !changed {
		// The device echoes only writes that change something
		// (protocol.md 9.3).
		return
	}
	if u.acked(wire.TypeGrid, rid) {
		u.send(u.undo(rid))
		echo := proto.Clone(m).(*pb.GridMessage)
		u.send(withID(echo, rid))
	}
	u.scheduleDirty()
}

func (u *Unit) setBypass(r, c int, b bool) bool {
	cb := u.live.Bypass[r].ColBypass[c]
	changed := false
	for s, sb := range cb.SceneBypass {
		if cb.GetSceneMode() && uint32(s) != u.scene {
			continue
		}
		if sb.Bypass != b {
			sb.Bypass = b
			changed = true
		}
	}
	return changed
}

// setParams writes parameter values into a model. A write to a parameter
// with one value per scene changes the active scene's value. Writes are
// always acknowledged, changed or not (protocol.md 5.4), so this reports
// true for any value written.
func (u *Unit) setParams(target *pb.Model, params []*pb.Param) bool {
	wrote := false
	for _, sp := range params {
		i := int(sp.GetIndex())
		if i >= len(target.Params) || len(sp.ParamValues) != 1 {
			continue
		}
		tp := target.Params[i]
		v := proto.Clone(sp.ParamValues[0]).(*pb.ParamValue)
		if tp.GetSceneMode() && len(tp.ParamValues) == 8 {
			tp.ParamValues[u.scene] = v
		} else {
			tp.ParamValues = []*pb.ParamValue{v}
		}
		wrote = true
	}
	return wrote
}

// addBlock puts a new block in a slot (protocol.md 9.5).
func (u *Unit) addBlock(r, c int, hash uint32, rid uint64) {
	m := &pb.Model{Hash: proto.Uint32(hash)}
	for range 5 {
		m.Params = append(m.Params, positionalParam(0.5))
	}
	u.live.Chains[r].Models[c] = m
	cb := u.live.Bypass[r].ColBypass[c]
	cb.SceneMode = proto.Bool(false)
	for _, sb := range cb.SceneBypass {
		sb.Bypass = false
	}

	if u.acked(wire.TypeGrid, rid) {
		u.send(u.undo(rid))
		full := proto.Clone(m).(*pb.Model)
		full.Column = proto.Uint32(uint32(c))
		for i, p := range full.Params {
			p.Index = proto.Uint32(uint32(i))
		}
		bp := &pb.Bypass{Row: proto.Uint32(uint32(r)), ColBypass: []*pb.ColBypass{proto.Clone(cb).(*pb.ColBypass)}}
		bp.ColBypass[0].Column = proto.Uint32(uint32(c))
		u.send(withID(gridMsg(&pb.BinaryPreset{
			Chains: []*pb.Chain{{Row: proto.Uint32(uint32(r)), Models: []*pb.Model{full}}},
			Bypass: []*pb.Bypass{bp},
		}), rid))
	}
	meta := &pb.Model{Column: proto.Uint32(uint32(c))}
	for i := range 5 {
		meta.Params = append(meta.Params, &pb.Param{Index: proto.Uint32(uint32(i)), DynamicSteps: []string{"low", "high"}})
	}
	u.send(withID(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(uint32(r)), Models: []*pb.Model{meta}}}}), rid))
	u.sidechain()
	u.send(&pb.ModelPresetMessage{Action: pb.MessageAction_UPDATE})
	u.scheduleDirty()
}

// gridDelete removes blocks (protocol.md 9.6).
func (u *Unit) gridDelete(m *pb.GridMessage, rid uint64) {
	for _, ch := range m.GetPreset().GetChains() {
		r := int(ch.GetRow())
		if r >= 4 {
			continue
		}
		for _, md := range ch.GetModels() {
			c := int(md.GetColumn())
			if c >= 8 || u.live.Chains[r].Models[c].GetHash() == 0 {
				continue
			}
			u.removeBlock(r, c, rid, m)
		}
	}
}

func (u *Unit) removeBlock(r, c int, rid uint64, req *pb.GridMessage) {
	old := u.live.Chains[r].Models[c]
	u.live.Chains[r].Models[c] = &pb.Model{Hash: proto.Uint32(0)}
	cb := u.live.Bypass[r].ColBypass[c]
	for _, sb := range cb.SceneBypass {
		sb.Bypass = false
	}
	if u.acked(wire.TypeGrid, rid) {
		u.send(u.undo(rid))
		echo := req
		if echo == nil {
			echo = &pb.GridMessage{Preset: &pb.BinaryPreset{Chains: []*pb.Chain{{
				Row: proto.Uint32(uint32(r)), Models: []*pb.Model{{Column: proto.Uint32(uint32(c))}},
			}}}}
		}
		echo = proto.Clone(echo).(*pb.GridMessage)
		echo.Action = pb.MessageAction_DELETE
		u.send(withID(echo, rid))
	}
	clearing := &pb.Model{Column: proto.Uint32(uint32(c))}
	for i := range old.Params {
		clearing.Params = append(clearing.Params, &pb.Param{Index: proto.Uint32(uint32(i)), ParamValues: []*pb.ParamValue{floatValue(0)}})
	}
	u.send(withID(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(uint32(r)), Models: []*pb.Model{clearing}}}}), rid))
	reset := bypassPreset(r, c, false)
	u.send(withID(gridMsg(reset), rid))
	u.send(withID(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(uint32(r))}}}), rid))
	u.sidechain()
	u.scheduleDirty()
}

// scheduleDirty pushes PresetDirty, without request_id, after DirtyDelay
// (protocol.md 5.4).
func (u *Unit) scheduleDirty() {
	time.AfterFunc(u.opts.DirtyDelay, func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.dirty = !proto.Equal(u.live, u.library[u.pos])
		u.send(&pb.PresetDirtyMessage{Action: pb.MessageAction_UPDATE, IsDirty: u.dirty})
	})
}

// Changes made on the unit. Each pushes what the device pushed in E4 and
// E5 (protocol.md 8.1), without request_id.

// UnitSelectScene switches scenes on the unit.
func (u *Unit) UnitSelectScene(n uint32) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.setScene(n, 0)
}

// UnitSetBypass bypasses or enables a block on the unit.
func (u *Unit) UnitSetBypass(r, c int, b bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.setBypass(r, c, b) {
		u.send(gridMsg(bypassPreset(r, c, b)))
		u.scheduleDirty()
	}
}

// UnitSetOutputMuted mutes or unmutes a row's output on the unit.
func (u *Unit) UnitSetOutputMuted(r int, muted bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	v := float32(0)
	if muted {
		v = 1
	}
	params := []*pb.Param{{Index: proto.Uint32(2), ParamValues: []*pb.ParamValue{floatValue(v)}}}
	u.setParams(u.live.Chains[r].OutputControl[0], params)
	u.send(u.undo(0))
	u.send(gridMsg(&pb.BinaryPreset{Chains: []*pb.Chain{{Row: proto.Uint32(uint32(r)), OutputControl: []*pb.Model{{Params: params}}}}}))
	u.scheduleDirty()
}

// UnitRecall switches to another preset of the setlist on the unit.
func (u *Unit) UnitRecall(position uint32) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.recall(presetKey{Setlist, position, false}, 0)
}

// UnitAddBlock adds a block on the unit.
func (u *Unit) UnitAddBlock(r, c int, hash uint32) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.addBlock(r, c, hash, 0)
}

// UnitRemoveBlock removes a block on the unit.
func (u *Unit) UnitRemoveBlock(r, c int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.live.Chains[r].Models[c].GetHash() != 0 {
		u.removeBlock(r, c, 0, nil)
	}
}

// Inspection, for test assertions.

// Scene returns the active scene.
func (u *Unit) Scene() uint32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.scene
}

// Position returns the loaded preset's setlist and position.
func (u *Unit) Position() (string, uint32) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.pos.folder, u.pos.position
}

// Bypassed reports a block's bypass state in the active scene.
func (u *Unit) Bypassed(r, c int) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.live.Bypass[r].ColBypass[c].SceneBypass[u.scene].GetBypass()
}

// Model returns the model hash in a slot (0 when empty).
func (u *Unit) Model(r, c int) uint32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.live.Chains[r].Models[c].GetHash()
}

// Param returns a block parameter's value in the active scene.
func (u *Unit) Param(r, c, i int) float32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.paramValue(u.live.Chains[r].Models[c], i)
}

// OutputParam returns a row output control parameter.
func (u *Unit) OutputParam(r, i int) float32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.paramValue(u.live.Chains[r].OutputControl[0], i)
}

// InputParam returns a row input control parameter.
func (u *Unit) InputParam(r, i int) float32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.paramValue(u.live.Chains[r].InputControl[0], i)
}

func (u *Unit) paramValue(m *pb.Model, i int) float32 {
	if i >= len(m.Params) {
		return 0
	}
	vals := m.Params[i].ParamValues
	if len(vals) == 8 {
		return vals[u.scene].GetFloatValue()
	}
	if len(vals) == 0 {
		return 0
	}
	return vals[0].GetFloatValue()
}

// Dirty reports the unsaved-changes flag the unit last pushed or reported.
func (u *Unit) Dirty() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.dirty
}

// Connected reports whether the host's last Connection message said
// connected:true.
func (u *Unit) Connected() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.connected
}
