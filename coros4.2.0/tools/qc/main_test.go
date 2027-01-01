package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fakeqc"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// syncBuffer is a bytes.Buffer safe for concurrent writes and reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type result struct {
	code           int
	stdout, stderr string
}

// runQC runs qc against u inside the current synctest bubble.
func runQC(ctx context.Context, u *fakeqc.Unit, stdin string, args ...string) result {
	var out, errOut syncBuffer
	code := run(ctx, args, env{
		stdin:  strings.NewReader(stdin),
		stdout: &out,
		stderr: &errOut,
		open: func(path string) (quadcortex.Transport, string, error) {
			if path == "" {
				path = "/dev/hidraw-fake"
			}
			return u, path, nil
		},
		find: func() ([]string, error) { return []string{"/dev/hidraw-fake"}, nil },
	})
	return result{code, out.String(), errOut.String()}
}

func contains(t *testing.T, what, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%s lacks %q:\n%s", what, p, s)
		}
	}
}

func gridWrites(u *fakeqc.Unit) int {
	n := 0
	for _, m := range u.Received() {
		if g, ok := m.Msg.(*pb.GridMessage); ok && g.GetAction() != pb.MessageAction_READ {
			n++
		}
	}
	return n
}

func TestStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "", "status", "1A/4", "1A/2")
		if r.code != exitOK {
			t.Fatalf("exit %d\n%s", r.code, r.stderr)
		}
		contains(t, "stdout", r.stdout,
			`unit:     "Fake Cortex" (QC), CorOS 4.2.0`,
			`preset:   "/media/p4/Presets/Test Setlist" #0 "Clean"`,
			"scene:    A", "unsaved:  no",
			"row 2A:   output muted no, noise gate on",
			"blocks:   5", "2B/8 model 7000: enabled in scene A",
			"1A/5 model 2000: enabled in scene A (bypass per scene: B,D,F,H bypassed)",
			"1A/4: model 16005", "param 1 = 0 (per scene: A=0 B=0.125",
			"1A/2: empty")
		contains(t, "stderr", r.stderr, "connected to \"Fake Cortex\"", "[connect=cc request-id-base=4294967296 read-ids=off]")
		if gridWrites(u) != 0 {
			t.Errorf("status wrote to the unit")
		}
		if !u.Closed() || u.Connected() {
			t.Errorf("session not closed")
		}
	})
}

func TestSceneRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "", "scene")
		if r.code != exitOK || r.stdout != "A\n" {
			t.Errorf("exit %d, stdout %q", r.code, r.stdout)
		}
	})
}

func TestChangeDeclined(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, answer := range []string{"", "n\n", "no\n", "maybe\n"} {
			u := fakeqc.New(fakeqc.Options{})
			r := runQC(t.Context(), u, answer, "bypass", "2B/8", "on")
			if r.code != exitDeclined || !strings.Contains(r.stdout, "not sent") {
				t.Errorf("answer %q: exit %d\n%s", answer, r.code, r.stdout)
			}
			contains(t, "stdout", r.stdout, "before:   2B/8 model 7000: enabled",
				"request:  Grid UPDATE preset{bypass{row:3 colBypass{column:7 sceneBypass{bypass:true}}}}",
				"Send this to the unit? [y/N]")
			if gridWrites(u) != 0 || u.Bypassed(3, 7) {
				t.Errorf("a declined change reached the unit")
			}
		}
	})
}

func TestChangeConfirmed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "y\n", "-settle", "300ms", "bypass", "2B/8", "on")
		if r.code != exitOK {
			t.Fatalf("exit %d\n%s\n%s", r.code, r.stdout, r.stderr)
		}
		if !u.Bypassed(3, 7) {
			t.Errorf("unit not bypassed")
		}
		contains(t, "stdout", r.stdout,
			"sent:     +0.000s Grid UPDATE request_id=",
			"received:", "UndoRedo UPDATE", "<- echo",
			"PresetDirty UPDATE is_dirty:true",
			"result:   acknowledged by echo",
			"after:    2B/8 model 7000: bypassed in scene A (read back)",
			"check:    MATCH (bypassed)")
		if strings.Contains(r.stdout, "KeepAlive") {
			t.Errorf("keepalives shown without -all")
		}
	})
}

func TestChanges(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		check func(*fakeqc.Unit) bool
		want  []string
	}{
		{[]string{"scene", "c"}, func(u *fakeqc.Unit) bool { return u.Scene() == 2 },
			[]string{"request:  Scene UPDATE selected_scene:2", "check:    MATCH (C)"}},
		{[]string{"preset", fakeqc.Setlist, "2"}, func(u *fakeqc.Unit) bool { _, p := u.Position(); return p == 2 },
			[]string{"RecallPreset UPDATE", "check:    MATCH"}},
		{[]string{"mute", "2b", "on"}, func(u *fakeqc.Unit) bool { return u.OutputParam(3, 2) == 1 },
			[]string{"row 2B output muted: yes (read back)", "check:    MATCH (muted yes)"}},
		{[]string{"gate", "2A", "off"}, func(u *fakeqc.Unit) bool { return u.InputParam(2, 1) == 0 },
			[]string{"row 2A noise gate: off (read back)", "check:    MATCH (off)"}},
		{[]string{"param", "1A/1", "2", "0.25"}, func(u *fakeqc.Unit) bool { return u.Param(0, 0, 2) == 0.25 },
			[]string{"check:    MATCH (0.25)"}},
		{[]string{"add", "1A/2", "16005"}, func(u *fakeqc.Unit) bool { return u.Model(0, 1) == 16005 },
			[]string{"check:    MATCH (model 16005)"}},
		{[]string{"remove", "2B/8"}, func(u *fakeqc.Unit) bool { return u.Model(3, 7) == 0 },
			[]string{"Grid DELETE", "check:    MATCH (empty)"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := fakeqc.New(fakeqc.Options{})
				r := runQC(t.Context(), u, "", append([]string{"-yes", "-settle", "200ms"}, tc.args...)...)
				if r.code != exitOK || !tc.check(u) {
					t.Fatalf("exit %d, unit check %v\n%s\n%s", r.code, tc.check(u), r.stdout, r.stderr)
				}
				contains(t, "stdout", r.stdout, tc.want...)
				if strings.Contains(r.stdout, "[y/N]") {
					t.Errorf("asked despite -yes")
				}
			})
		})
	}
}

func TestChangeWithoutEcho(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		// Enabling an enabled block: the unit sends no echo.
		r := runQC(t.Context(), u, "", "-yes", "-settle", "0", "bypass", "2B/8", "off")
		if r.code != exitOK {
			t.Fatalf("exit %d\n%s", r.code, r.stdout)
		}
		contains(t, "stdout", r.stdout, "result:   no echo; the state read back from the unit shows the change",
			"sent:     ", "RecallPreset READ", "check:    MATCH (enabled)")
	})
}

func TestChangeMismatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{IgnoreWrites: true})
		r := runQC(t.Context(), u, "", "-yes", "-settle", "0", "mute", "1A", "on")
		if r.code != exitMismatch {
			t.Fatalf("exit %d\n%s", r.code, r.stdout)
		}
		contains(t, "stdout", r.stdout, "result:   error", "write not acknowledged",
			"check:    MISMATCH: want muted yes, the unit reports muted no")
	})
}

func TestChangeInvalid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "", "-yes", "bypass", "1A/2", "on")
		if r.code != exitUsage || !strings.Contains(r.stdout, "not sent: SetBypass: quadcortex: invalid argument: no block at 1A/2") {
			t.Errorf("exit %d\n%s", r.code, r.stdout)
		}
		if gridWrites(u) != 0 {
			t.Errorf("sent a write for an empty slot")
		}
	})
}

func TestPresetWarnsAboutUnsavedChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		u.UnitSetBypass(3, 7, true)
		time.Sleep(time.Second) // dirty push
		r := runQC(t.Context(), u, "n\n", "preset", fakeqc.Setlist, "1")
		contains(t, "stdout", r.stdout, "unsaved changes: yes", "warning:  the live preset has unsaved changes")
		if r.code != exitDeclined {
			t.Errorf("exit %d", r.code)
		}
	})
}

func TestTrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "", "-trace", "status")
		if r.code != exitOK {
			t.Fatalf("exit %d", r.code)
		}
		// The ResetCommsBuffers request: report ID 2, FIRST|LAST.
		contains(t, "stderr", r.stderr, "-> 02 ", " c0 ", "<- 01 ", "padding)")
	})
}

func TestConnectMinimalFlag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "", "-connect", "minimal", "status")
		if r.code != exitOK {
			t.Fatalf("exit %d", r.code)
		}
		contains(t, "stderr", r.stderr, "[connect=minimal ")
		for _, typ := range u.ReceivedTypes() {
			if typ == wire.TypeIOSettings {
				t.Errorf("minimal connect sent the READ burst")
			}
		}
	})
}

func TestRequestIDFlags(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		r := runQC(t.Context(), u, "", "-yes", "-settle", "0", "-request-id-base", "1", "-read-ids", "on", "scene", "B")
		if r.code != exitOK {
			t.Fatalf("exit %d\n%s\n%s", r.code, r.stdout, r.stderr)
		}
		contains(t, "stderr", r.stderr, "request-id-base=1 read-ids=on")
		reads, small := 0, true
		for _, m := range u.Received() {
			id, ok := wire.RequestID(m.Msg)
			if a, _ := wire.Action(m.Msg); a == pb.MessageAction_READ {
				reads++
				if !ok {
					t.Errorf("%v READ without request_id", m.Type)
				}
			}
			if ok && id >= 1<<32 {
				small = false
			}
		}
		if reads == 0 || !small {
			t.Errorf("reads %d, all IDs small %v", reads, small)
		}
	})
}

func TestConnectFailureReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{IdentityDelay: 500 * time.Millisecond})
		r := runQC(t.Context(), u, "", "-connect", "minimal", "status")
		if r.code != exitError {
			t.Fatalf("exit %d", r.code)
		}
		contains(t, "stderr", r.stderr, "qc: connect failed [connect=minimal",
			"qc:   ok      ResetCommsBuffers", "qc:   FAILED  read RecallPreset: quadcortex: no reply")
		r = runQC(t.Context(), fakeqc.New(fakeqc.Options{IdentityDelay: 500 * time.Millisecond}), "", "status")
		if r.code != exitOK {
			t.Errorf("default connect against a busy unit: exit %d\n%s", r.code, r.stderr)
		}
	})
}

func TestWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		ctx, cancel := context.WithCancel(t.Context())
		var out syncBuffer
		done := make(chan int)
		go func() {
			done <- run(ctx, []string{"watch"}, env{
				stdin: strings.NewReader(""), stdout: &out, stderr: &syncBuffer{},
				open: func(string) (quadcortex.Transport, string, error) { return u, "/dev/hidraw-fake", nil },
			})
		}()
		time.Sleep(time.Second)
		u.UnitSelectScene(5)
		u.UnitSetOutputMuted(0, true)
		time.Sleep(time.Second)
		cancel()
		if code := <-done; code != exitOK {
			t.Errorf("exit %d", code)
		}
		var kinds []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("not JSON: %q", line)
			}
			kinds = append(kinds, m["event"].(string))
			if m["event"] == "SceneChanged" && (m["scene"] != "F" || m["origin"] != "unit") {
				t.Errorf("scene event %v", m)
			}
		}
		want := []string{"State", "SceneChanged", "RowChanged", "DirtyChanged"}
		if strings.Join(kinds, ",") != strings.Join(want, ",") {
			t.Errorf("events %v, want %v", kinds, want)
		}
	})
}

func TestUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := fakeqc.New(fakeqc.Options{})
		for _, args := range [][]string{
			{}, {"frobnicate"}, {"bypass", "2B/9", "on"}, {"bypass", "2B/8", "maybe"}, {"scene", "Z"},
			{"preset", "x"}, {"preset", "x", "-1"}, {"mute", "3A", "on"}, {"param", "1A/1", "x", "1"},
			{"add", "1A/2", "0"}, {"-connect", "fast", "status"}, {"devices", "x"}, {"watch", "x"},
			{"-read-ids", "maybe", "status"}, {"-request-id-base", "-1", "status"},
		} {
			if r := runQC(t.Context(), u, "", args...); r.code != exitUsage {
				t.Errorf("%v: exit %d", args, r.code)
			}
		}
		if len(u.Received()) != 0 {
			t.Errorf("usage errors talked to the unit")
		}
		if r := runQC(t.Context(), u, "", "-h"); r.code != exitOK || !strings.Contains(r.stderr, "Read-only commands") {
			t.Errorf("-h: exit %d", r.code)
		}
		if r := runQC(t.Context(), u, "", "devices"); r.code != exitOK || r.stdout != "/dev/hidraw-fake\n" {
			t.Errorf("devices: exit %d, %q", r.code, r.stdout)
		}
	})
}
