// Command qc talks to a Quad Cortex running CorOS 4.2.0 over USB. It is
// meant for hardware checks and scripting: it is read-only unless told to
// change something, asks before every change, and reports what it sent,
// what came back and whether the unit ended up in the expected state.
//
// Usage:
//
//	qc [flags] <command> [arguments]
//
// Run "qc -h" for the commands and flags.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/hidraw"
)

// Exit codes.
const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitMismatch = 3
	exitDeclined = 4
)

// env is what run needs from the outside world.
type env struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	// open opens the transport; path is the -device flag ("" = find).
	open func(path string) (quadcortex.Transport, string, error)
	// find lists candidate device nodes.
	find func() ([]string, error)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], env{
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
		open:   openHidraw,
		find:   hidraw.Find,
	}))
}

func openHidraw(path string) (quadcortex.Transport, string, error) {
	var t *hidraw.Transport
	var err error
	if path == "" {
		t, err = hidraw.Open()
	} else {
		t, err = hidraw.OpenPath(path)
	}
	if err != nil {
		return nil, "", err
	}
	return t, t.Path(), nil
}

const usage = `qc talks to a Quad Cortex running CorOS 4.2.0 over USB.

Usage:
  qc [flags] <command> [arguments]

Read-only commands:
  devices                    list Quad Cortex hidraw nodes (doesn't connect)
  status [cell...]           identity, preset, scene, unsaved changes, rows,
                             blocks; details for the given cells
  scene                      print the active scene
  watch                      print the state, then every event, as JSON lines
                             until interrupted

Commands that change the unit (each asks first, unless -yes):
  scene <A-H>                switch scene
  preset [-factory] <setlist> <position>
                             recall a preset; position is zero-based, as on
                             the wire; -factory is unconfirmed
  bypass <cell> on|off       bypass (on) or enable (off) a block
  mute <row> on|off          mute or unmute a row's output
  gate <row> on|off          switch a row input's noise gate
  param <cell> <index> <value>
                             set a block parameter
  add <cell> <model>         add a block (model hash) to an empty slot
  remove <cell>              remove a block

Rows are 1A, 1B, 2A, 2B; cells are <row>/<column> with columns 1-8, e.g. 2B/8.
Close Cortex Control before using qc: sharing the unit is untested.

Exit status: 0 ok, 1 error, 2 usage, 3 the unit didn't end up as expected,
4 change declined.

Flags:
`

type options struct {
	device   string
	connect  string
	idBase   uint64
	readIDs  string
	trace    bool
	yes      bool
	settle   time.Duration
	timeout  time.Duration
	all      bool
	announce string
	verbose  bool
}

func run(ctx context.Context, args []string, e env) int {
	fs := flag.NewFlagSet("qc", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	var o options
	fs.StringVar(&o.device, "device", "", "hidraw node, e.g. /dev/hidraw3 (default: find the unit)")
	fs.StringVar(&o.connect, "connect", "cc", "connect sequence: cc (Cortex Control's order), burst, or minimal")
	fs.Uint64Var(&o.idBase, "request-id-base", quadcortex.DefaultRequestIDBase, "first request ID of writes (and of READs with -read-ids on)")
	fs.StringVar(&o.readIDs, "read-ids", "off", "on: READs carry request IDs; off: none, as Cortex Control sends them")
	fs.BoolVar(&o.trace, "trace", false, "hex-dump every report to stderr (contains the unit's serial number; don't publish)")
	fs.BoolVar(&o.yes, "yes", false, "change the unit without asking")
	fs.DurationVar(&o.settle, "settle", time.Second, "after a change, how long to keep listening before reading back")
	fs.DurationVar(&o.timeout, "timeout", 30*time.Second, "overall time limit (not for watch)")
	fs.BoolVar(&o.all, "all", false, "in change reports, also show keepalives, meters and metronome pushes")
	fs.StringVar(&o.announce, "announce", quadcortex.DefaultAnnouncedVersion, "Cortex Control version to announce")
	fs.BoolVar(&o.verbose, "v", false, "log protocol details to stderr")
	fs.Usage = func() {
		fmt.Fprint(e.stderr, usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	c := &cli{env: e, opts: o}
	cmd, rest := fs.Arg(0), fs.Args()[1:]
	if cmd == "devices" {
		return c.devices(rest)
	}
	plan, err := c.plan(cmd, rest)
	if err != nil {
		fmt.Fprintf(e.stderr, "qc: %v\n", err)
		return exitUsage
	}
	var seq quadcortex.ConnectSequence
	switch o.connect {
	case "cc":
		seq = quadcortex.CortexControl
	case "burst":
		seq = quadcortex.WithReadBurst
	case "minimal":
		seq = quadcortex.Minimal
	default:
		fmt.Fprintf(e.stderr, "qc: -connect %q: want cc, burst or minimal\n", o.connect)
		return exitUsage
	}
	if _, err := parseOnOff(o.readIDs); err != nil {
		fmt.Fprintf(e.stderr, "qc: -read-ids %v\n", err)
		return exitUsage
	}
	if cmd != "watch" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.timeout)
		defer cancel()
	}
	return c.session(ctx, seq, plan)
}

type cli struct {
	env  env
	opts options
	tap  *tap
	dev  *quadcortex.Device
}

func (c *cli) printf(format string, args ...any) { fmt.Fprintf(c.env.stdout, format, args...) }

func (c *cli) devices(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(c.env.stderr, "qc: devices takes no arguments")
		return exitUsage
	}
	paths, err := c.env.find()
	if err != nil {
		fmt.Fprintf(c.env.stderr, "qc: %v\n", err)
		return exitError
	}
	if len(paths) == 0 {
		c.printf("no Quad Cortex found\n")
		return exitOK
	}
	for _, p := range paths {
		c.printf("%s\n", p)
	}
	return exitOK
}

// plan is a parsed command, ready to run once connected.
type plan struct {
	run func(ctx context.Context) int
}

func (c *cli) plan(cmd string, args []string) (*plan, error) {
	nargs := func(n int, form string) error {
		if len(args) != n {
			return fmt.Errorf("usage: qc %s %s", cmd, form)
		}
		return nil
	}
	switch cmd {
	case "status":
		var cells []quadcortex.Cell
		for _, a := range args {
			cell, err := quadcortex.ParseCell(a)
			if err != nil {
				return nil, err
			}
			cells = append(cells, cell)
		}
		return &plan{func(ctx context.Context) int { return c.status(cells) }}, nil

	case "watch":
		if err := nargs(0, ""); err != nil {
			return nil, err
		}
		return &plan{c.watch}, nil

	case "scene":
		if len(args) == 0 {
			return &plan{func(context.Context) int { c.printf("%v\n", c.dev.State().Scene); return exitOK }}, nil
		}
		if err := nargs(1, "[A-H]"); err != nil {
			return nil, err
		}
		s, err := quadcortex.ParseScene(args[0])
		if err != nil {
			return nil, err
		}
		return c.change(sceneChange(s)), nil

	case "preset":
		pf := flag.NewFlagSet("preset", flag.ContinueOnError)
		pf.SetOutput(c.env.stderr)
		factory := pf.Bool("factory", false, "recall a factory preset (unconfirmed)")
		if err := pf.Parse(args); err != nil {
			return nil, err
		}
		args = pf.Args()
		if err := nargs(2, "[-factory] <setlist> <position>"); err != nil {
			return nil, err
		}
		pos, err := strconv.Atoi(args[1])
		ref := quadcortex.PresetRef{Setlist: args[0], Position: pos, Factory: *factory}
		if err != nil || !ref.Valid() {
			return nil, fmt.Errorf("preset %q %q: want a setlist path and a zero-based position", args[0], args[1])
		}
		return c.change(presetChange(ref)), nil

	case "bypass":
		if err := nargs(2, "<cell> on|off"); err != nil {
			return nil, err
		}
		cell, err := quadcortex.ParseCell(args[0])
		if err != nil {
			return nil, err
		}
		on, err := parseOnOff(args[1])
		if err != nil {
			return nil, err
		}
		return c.change(bypassChange(cell, on)), nil

	case "mute", "gate":
		if err := nargs(2, "<row> on|off"); err != nil {
			return nil, err
		}
		row, err := quadcortex.ParseRow(args[0])
		if err != nil {
			return nil, err
		}
		on, err := parseOnOff(args[1])
		if err != nil {
			return nil, err
		}
		if cmd == "mute" {
			return c.change(muteChange(row, on)), nil
		}
		return c.change(gateChange(row, on)), nil

	case "param":
		if err := nargs(3, "<cell> <index> <value>"); err != nil {
			return nil, err
		}
		cell, err := quadcortex.ParseCell(args[0])
		if err != nil {
			return nil, err
		}
		index, err := strconv.Atoi(args[1])
		if err != nil || index < 0 {
			return nil, fmt.Errorf("parameter index %q", args[1])
		}
		v, err := strconv.ParseFloat(args[2], 64)
		if err != nil {
			return nil, fmt.Errorf("parameter value %q", args[2])
		}
		return c.change(paramChange(cell, index, v)), nil

	case "add":
		if err := nargs(2, "<cell> <model>"); err != nil {
			return nil, err
		}
		cell, err := quadcortex.ParseCell(args[0])
		if err != nil {
			return nil, err
		}
		m, err := strconv.ParseUint(args[1], 10, 32)
		if err != nil || m == 0 {
			return nil, fmt.Errorf("model %q: want a nonzero model hash", args[1])
		}
		return c.change(addChange(cell, quadcortex.ModelID(m))), nil

	case "remove":
		if err := nargs(1, "<cell>"); err != nil {
			return nil, err
		}
		cell, err := quadcortex.ParseCell(args[0])
		if err != nil {
			return nil, err
		}
		return c.change(removeChange(cell)), nil
	}
	return nil, fmt.Errorf("unknown command %q (qc -h lists them)", cmd)
}

func parseOnOff(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, fmt.Errorf("%q: want on or off", s)
}

// session connects, runs the plan and disconnects.
func (c *cli) session(ctx context.Context, seq quadcortex.ConnectSequence, p *plan) int {
	t, path, err := c.env.open(c.opts.device)
	if err != nil {
		fmt.Fprintf(c.env.stderr, "qc: %v\n", err)
		if errors.Is(err, hidraw.ErrNotFound) || errors.Is(err, os.ErrPermission) {
			fmt.Fprintln(c.env.stderr, "qc: is the unit plugged in, and may you open its hidraw node? (see the module README)")
		}
		return exitError
	}
	var trace io.Writer
	if c.opts.trace {
		trace = c.env.stderr
	}
	c.tap = newTap(t, trace)
	readIDs, _ := parseOnOff(c.opts.readIDs)
	opts := []quadcortex.Option{
		quadcortex.WithConnectSequence(seq),
		quadcortex.WithAnnouncedVersion(c.opts.announce),
		quadcortex.WithRequestIDBase(c.opts.idBase),
		quadcortex.WithReadRequestIDs(readIDs),
	}
	if c.opts.verbose {
		opts = append(opts, quadcortex.WithLogger(slog.New(slog.NewTextHandler(c.env.stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	}
	settings := fmt.Sprintf("connect=%v request-id-base=%d read-ids=%s", seq, c.opts.idBase, c.opts.readIDs)
	dev, err := quadcortex.Connect(ctx, c.tap, opts...)
	if err != nil {
		t.Close()
		var ce *quadcortex.ConnectError
		if errors.As(err, &ce) {
			fmt.Fprintf(c.env.stderr, "qc: connect failed [%s]\n", settings)
			for _, done := range ce.Completed {
				fmt.Fprintf(c.env.stderr, "qc:   ok      %s\n", done)
			}
			fmt.Fprintf(c.env.stderr, "qc:   FAILED  %s: %v\n", ce.Step, ce.Err)
			return exitError
		}
		fmt.Fprintf(c.env.stderr, "qc: %v\n", err)
		return exitError
	}
	c.dev = dev
	defer func() {
		if err := dev.Close(); err != nil {
			fmt.Fprintf(c.env.stderr, "qc: close: %v\n", err)
		}
	}()
	id := dev.Identity()
	fmt.Fprintf(c.env.stderr, "qc: connected to %q (%s), CorOS %s, on %s [%s]\n", id.Name, id.DeviceType, id.Release, path, settings)
	if !id.Supported() {
		fmt.Fprintf(c.env.stderr, "qc: warning: this tool was written for CorOS %s; the unit runs %q\n", quadcortex.Release, id.Release)
	}
	return p.run(ctx)
}

// confirm asks the user; -yes answers for them.
func (c *cli) confirm(question string) bool {
	if c.opts.yes {
		return true
	}
	fmt.Fprintf(c.env.stdout, "%s [y/N] ", question)
	line, _ := bufio.NewReader(c.env.stdin).ReadString('\n')
	answer := strings.TrimSpace(line)
	if !isTerminal(c.env.stdin) {
		// Nobody typed the answer, so the terminal didn't echo it.
		fmt.Fprintln(c.env.stdout, answer)
	}
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true
	}
	return false
}

// isTerminal reports whether r is a terminal.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
