package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// change is one state-changing command.
type change struct {
	what    string    // in words
	request string    // the request's shape, as in protocol.md
	ack     wire.Type // the type of the echo
	note    string    // what the evidence leaves open, if anything
	show    func(quadcortex.State) string
	warn    func(quadcortex.State) string
	do      func(context.Context, *quadcortex.Device) error
	// expect reports whether the state shows the change, and what it shows.
	expect func(quadcortex.State) (ok bool, want, got string)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func showBlock(st quadcortex.State, c quadcortex.Cell) string {
	b, ok := st.Block(c)
	if !ok {
		return fmt.Sprintf("%v is empty", c)
	}
	state := "enabled"
	if b.Bypassed {
		state = "bypassed"
	}
	s := fmt.Sprintf("%v model %d: %s in scene %v", c, b.Model, state, st.Scene)
	if b.BypassPerScene {
		s += " (bypass per scene: " + sceneList(b.Bypass) + " bypassed)"
	}
	return s
}

func sceneList(per [quadcortex.NumScenes]bool) string {
	var names []string
	for s, on := range per {
		if on {
			names = append(names, quadcortex.Scene(s).String())
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ",")
}

func sceneChange(s quadcortex.Scene) change {
	return change{
		what:    fmt.Sprintf("switch to scene %v", s),
		request: fmt.Sprintf("Scene UPDATE selected_scene:%d", s),
		ack:     wire.TypeScene,
		show:    func(st quadcortex.State) string { return "scene " + st.Scene.String() },
		do:      func(ctx context.Context, d *quadcortex.Device) error { return d.SetScene(ctx, s) },
		expect: func(st quadcortex.State) (bool, string, string) {
			return st.Scene == s, s.String(), st.Scene.String()
		},
	}
}

func presetChange(p quadcortex.PresetRef) change {
	ch := change{
		what:    fmt.Sprintf("recall preset %v", p),
		request: fmt.Sprintf("SetlistPosition UPDATE folder_key:%q position:%d is_factory:%v", p.Setlist, p.Position, p.Factory),
		ack:     wire.TypeSetlistPosition,
		show: func(st quadcortex.State) string {
			return fmt.Sprintf("preset %v %q, scene %v, unsaved changes: %s", st.Preset, st.PresetName, st.Scene, yesNo(st.Dirty))
		},
		warn: func(st quadcortex.State) string {
			if st.Dirty {
				return "the live preset has unsaved changes; the unit recalls without asking, and whether the changes survive is unknown"
			}
			return ""
		},
		do: func(ctx context.Context, d *quadcortex.Device) error { return d.RecallPreset(ctx, p) },
		expect: func(st quadcortex.State) (bool, string, string) {
			return st.Preset == p, p.String(), st.Preset.String()
		},
	}
	if p.Factory {
		ch.note = "recalling a factory preset was never observed"
	}
	return ch
}

func bypassChange(c quadcortex.Cell, on bool) change {
	want := "enabled"
	if on {
		want = "bypassed"
	}
	return change{
		what:    fmt.Sprintf("%s the block at %v", map[bool]string{true: "bypass", false: "enable"}[on], c),
		request: fmt.Sprintf("Grid UPDATE preset{bypass{row:%d colBypass{column:%d sceneBypass{bypass:%v}}}}", c.Row, c.Column, on),
		ack:     wire.TypeGrid,
		show:    func(st quadcortex.State) string { return showBlock(st, c) },
		warn: func(st quadcortex.State) string {
			if b, ok := st.Block(c); ok && b.BypassPerScene {
				return "this column's bypass is per scene; which scenes one write changes is unconfirmed"
			}
			return ""
		},
		do: func(ctx context.Context, d *quadcortex.Device) error { return d.SetBypass(ctx, c, on) },
		expect: func(st quadcortex.State) (bool, string, string) {
			b, ok := st.Block(c)
			got := "empty"
			if ok {
				got = map[bool]string{true: "bypassed", false: "enabled"}[b.Bypassed]
			}
			return ok && b.Bypassed == on, want, got
		},
	}
}

func muteChange(r quadcortex.Row, on bool) change {
	return change{
		what:    fmt.Sprintf("%s the output of row %v", map[bool]string{true: "mute", false: "unmute"}[on], r),
		request: fmt.Sprintf("Grid UPDATE preset{chains{row:%d output_control{params{index:2 param_values{float_value:%d}}}}}", r, b2i(on)),
		ack:     wire.TypeGrid,
		show: func(st quadcortex.State) string {
			return fmt.Sprintf("row %v output muted: %s", r, yesNo(st.OutputMuted(r)))
		},
		do: func(ctx context.Context, d *quadcortex.Device) error { return d.SetOutputMuted(ctx, r, on) },
		expect: func(st quadcortex.State) (bool, string, string) {
			return st.OutputMuted(r) == on, "muted " + yesNo(on), "muted " + yesNo(st.OutputMuted(r))
		},
	}
}

func gateChange(r quadcortex.Row, on bool) change {
	return change{
		what:    fmt.Sprintf("switch the noise gate of row %v's input %s", r, onOff(on)),
		request: fmt.Sprintf("Grid UPDATE preset{chains{row:%d input_control{params{index:1 param_values{float_value:%d}}}}}", r, b2i(on)),
		ack:     wire.TypeGrid,
		note:    "the polarity (1 = on) rests on the owner's account; check the unit's screen",
		show: func(st quadcortex.State) string {
			return fmt.Sprintf("row %v noise gate: %s", r, onOff(st.NoiseGate(r)))
		},
		do: func(ctx context.Context, d *quadcortex.Device) error { return d.SetNoiseGate(ctx, r, on) },
		expect: func(st quadcortex.State) (bool, string, string) {
			return st.NoiseGate(r) == on, onOff(on), onOff(st.NoiseGate(r))
		},
	}
}

func paramValue(st quadcortex.State, c quadcortex.Cell, index int) (float64, bool) {
	b, ok := st.Block(c)
	if !ok {
		return 0, false
	}
	for _, p := range b.Params {
		if p.Index == index {
			return p.Value, true
		}
	}
	return 0, false
}

func paramChange(c quadcortex.Cell, index int, v float64) change {
	return change{
		what:    fmt.Sprintf("set parameter %d of the block at %v to %g", index, c, v),
		request: fmt.Sprintf("Grid UPDATE preset{chains{row:%d models{column:%d params{index:%d param_values{float_value:%g}}}}}", c.Row, c.Column, index, float32(v)),
		ack:     wire.TypeGrid,
		show: func(st quadcortex.State) string {
			if pv, ok := paramValue(st, c, index); ok {
				return fmt.Sprintf("%v parameter %d = %g in scene %v", c, index, float32(pv), st.Scene)
			}
			return fmt.Sprintf("%v has no parameter %d", c, index)
		},
		warn: func(st quadcortex.State) string {
			b, _ := st.Block(c)
			for _, p := range b.Params {
				if p.Index == index && p.PerScene {
					return "this parameter has one value per scene; which scenes one write changes is unconfirmed"
				}
			}
			return ""
		},
		do: func(ctx context.Context, d *quadcortex.Device) error { return d.SetParameter(ctx, c, index, v) },
		expect: func(st quadcortex.State) (bool, string, string) {
			pv, ok := paramValue(st, c, index)
			return ok && float32(pv) == float32(v), fmt.Sprintf("%g", float32(v)), fmt.Sprintf("%g", float32(pv))
		},
	}
}

func addChange(c quadcortex.Cell, m quadcortex.ModelID) change {
	return change{
		what:    fmt.Sprintf("add a block of model %d at %v", m, c),
		request: fmt.Sprintf("Grid UPDATE preset{chains{row:%d models{column:%d hash:%d}}}", c.Row, c.Column, m),
		ack:     wire.TypeGrid,
		show:    func(st quadcortex.State) string { return showBlock(st, c) },
		do:      func(ctx context.Context, d *quadcortex.Device) error { return d.AddBlock(ctx, c, m) },
		expect: func(st quadcortex.State) (bool, string, string) {
			b, ok := st.Block(c)
			got := "empty"
			if ok {
				got = fmt.Sprintf("model %d", b.Model)
			}
			return ok && b.Model == m, fmt.Sprintf("model %d", m), got
		},
	}
}

func removeChange(c quadcortex.Cell) change {
	return change{
		what:    fmt.Sprintf("remove the block at %v", c),
		request: fmt.Sprintf("Grid DELETE preset{chains{row:%d models{column:%d}}}", c.Row, c.Column),
		ack:     wire.TypeGrid,
		show:    func(st quadcortex.State) string { return showBlock(st, c) },
		do:      func(ctx context.Context, d *quadcortex.Device) error { return d.RemoveBlock(ctx, c) },
		expect: func(st quadcortex.State) (bool, string, string) {
			b, ok := st.Block(c)
			got := "empty"
			if ok {
				got = fmt.Sprintf("model %d", b.Model)
			}
			return !ok, "empty", got
		},
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// change runs a state-changing command: it shows the plan, asks, sends,
// reports what went over the wire, reads the state back and checks it.
func (c *cli) change(ch change) *plan {
	return &plan{func(ctx context.Context) int {
		st := c.dev.State()
		c.printf("before:   %s\n", ch.show(st))
		c.printf("change:   %s\n", ch.what)
		c.printf("request:  %s\n", ch.request)
		if ch.note != "" {
			c.printf("note:     %s\n", ch.note)
		}
		if ch.warn != nil {
			if w := ch.warn(st); w != "" {
				c.printf("warning:  %s\n", w)
			}
		}
		if !c.confirm("Send this to the unit?") {
			c.printf("not sent\n")
			return exitDeclined
		}

		mark := c.tap.mark()
		start := time.Now()
		err := ch.do(ctx, c.dev)
		took := time.Since(start)
		if errors.Is(err, quadcortex.ErrInvalid) {
			c.printf("result:   not sent: %v\n", err)
			return exitUsage
		}
		if c.opts.settle > 0 {
			select {
			case <-time.After(c.opts.settle):
			case <-ctx.Done():
			}
		}
		frames := c.tap.since(mark)

		var writeID uint64
		echo := false
		for _, f := range frames {
			if f.dir == toDevice && !f.meta && writeID == 0 && f.typ == ch.ack {
				writeID = f.rid
			}
		}
		for _, f := range frames {
			if f.meta && !c.opts.all {
				continue
			}
			label := "received:"
			if f.dir == toDevice {
				label = "sent:    "
			}
			tag := ""
			if f.dir == fromDevice && writeID != 0 && f.rid == writeID && f.typ == ch.ack {
				tag = "  <- echo"
				echo = true
			}
			c.printf("%s %s%s\n", label, f.describe(start), tag)
		}

		code := exitOK
		switch {
		case err != nil:
			c.printf("result:   error after %v: %v\n", took.Round(time.Millisecond), err)
			if errors.Is(err, quadcortex.ErrUnconfirmedWrite) {
				c.printf("          the write may have reached the unit; check before retrying\n")
			}
			code = exitError
		case echo:
			c.printf("result:   acknowledged by echo (request_id %d) in %v\n", writeID, took.Round(time.Millisecond))
		default:
			c.printf("result:   no echo; the state read back from the unit shows the change (%v)\n", took.Round(time.Millisecond))
		}

		if rerr := c.dev.Refresh(ctx); rerr != nil {
			c.printf("after:    could not read the state back: %v\n", rerr)
			return exitError
		}
		st = c.dev.State()
		c.printf("after:    %s (read back)\n", ch.show(st))
		ok, want, got := ch.expect(st)
		if ok {
			c.printf("check:    MATCH (%s)\n", got)
			return code
		}
		c.printf("check:    MISMATCH: want %s, the unit reports %s\n", want, got)
		return exitMismatch
	}}
}
