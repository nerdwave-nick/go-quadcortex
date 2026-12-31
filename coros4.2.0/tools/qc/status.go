package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
)

// status prints the state read during connect.
func (c *cli) status(cells []quadcortex.Cell) int {
	id := c.dev.Identity()
	st := c.dev.State()
	c.printf("unit:     %q (%s), CorOS %s\n", id.Name, id.DeviceType, id.Release)
	c.printf("preset:   %v %q\n", st.Preset, st.PresetName)
	c.printf("scene:    %v\n", st.Scene)
	c.printf("unsaved:  %s\n", yesNo(st.Dirty))
	for r := range quadcortex.Row(quadcortex.NumRows) {
		c.printf("row %v:   output muted %s, noise gate %s\n", r, yesNo(st.OutputMuted(r)), onOff(st.NoiseGate(r)))
	}
	blocks := st.Blocks()
	c.printf("blocks:   %d\n", len(blocks))
	for _, b := range blocks {
		c.printf("  %s\n", showBlock(st, b.Cell))
	}
	for _, cell := range cells {
		b, ok := st.Block(cell)
		if !ok {
			c.printf("%v: empty\n", cell)
			continue
		}
		c.printf("%v: model %d, bypass per scene %s (bypassed in: %s)\n", cell, b.Model, yesNo(b.BypassPerScene), sceneList(b.Bypass))
		for _, p := range b.Params {
			if p.PerScene {
				vals := make([]string, len(p.Values))
				for i, v := range p.Values {
					vals[i] = fmt.Sprintf("%s=%g", quadcortex.Scene(i), float32(v))
				}
				c.printf("  param %d = %g (per scene: %s)\n", p.Index, float32(p.Value), strings.Join(vals, " "))
			} else {
				c.printf("  param %d = %g\n", p.Index, float32(p.Value))
			}
		}
	}
	return exitOK
}

// watch prints the state and then every event as JSON lines.
func (c *cli) watch(ctx context.Context) int {
	events, stop := c.dev.Subscribe()
	defer stop()
	enc := json.NewEncoder(c.env.stdout)
	st := c.dev.State()
	rows := map[string]any{}
	for r := range quadcortex.Row(quadcortex.NumRows) {
		rows[r.String()] = map[string]bool{"output_muted": st.OutputMuted(r), "noise_gate": st.NoiseGate(r)}
	}
	var blocks []map[string]any
	for _, b := range st.Blocks() {
		blocks = append(blocks, blockJSON(b))
	}
	enc.Encode(map[string]any{
		"time": time.Now().Format(time.RFC3339Nano), "event": "State",
		"setlist": st.Preset.Setlist, "position": st.Preset.Position, "factory": st.Preset.Factory,
		"name": st.PresetName, "scene": st.Scene.String(), "dirty": st.Dirty, "rows": rows, "blocks": blocks,
	})
	for {
		select {
		case <-ctx.Done():
			return exitOK
		case ev, ok := <-events:
			if !ok {
				return exitError
			}
			m := eventJSON(ev)
			m["time"] = time.Now().Format(time.RFC3339Nano)
			enc.Encode(m)
			if _, end := ev.(quadcortex.Disconnected); end {
				return exitError
			}
		}
	}
}

func blockJSON(b quadcortex.Block) map[string]any {
	params := map[string]float64{}
	for _, p := range b.Params {
		params[fmt.Sprint(p.Index)] = p.Value
	}
	return map[string]any{"cell": b.Cell.String(), "model": b.Model, "bypassed": b.Bypassed, "params": params}
}

func eventJSON(ev quadcortex.Event) map[string]any {
	switch ev := ev.(type) {
	case quadcortex.SceneChanged:
		return map[string]any{"event": "SceneChanged", "scene": ev.Scene.String(), "origin": ev.Origin.String()}
	case quadcortex.PresetChanged:
		return map[string]any{"event": "PresetChanged", "setlist": ev.Preset.Setlist, "position": ev.Preset.Position,
			"factory": ev.Preset.Factory, "name": ev.Name, "origin": ev.Origin.String()}
	case quadcortex.BlockChanged:
		m := map[string]any{"event": "BlockChanged", "cell": ev.Cell.String(), "empty": ev.Empty, "origin": ev.Origin.String()}
		if !ev.Empty {
			m["block"] = blockJSON(ev.Block)
		}
		return m
	case quadcortex.RowChanged:
		return map[string]any{"event": "RowChanged", "row": ev.Row.String(), "output_muted": ev.OutputMuted,
			"noise_gate": ev.NoiseGate, "origin": ev.Origin.String()}
	case quadcortex.DirtyChanged:
		return map[string]any{"event": "DirtyChanged", "dirty": ev.Dirty}
	case quadcortex.Disconnected:
		return map[string]any{"event": "Disconnected", "error": ev.Err.Error()}
	}
	return map[string]any{"event": fmt.Sprintf("%T", ev)}
}
