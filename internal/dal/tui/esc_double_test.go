package tui

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type lockedCaller struct {
	mu    sync.Mutex
	calls []callRecord
}

func (c *lockedCaller) Call(_ context.Context, method string, params, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, callRecord{method: method, params: params})
	return nil
}

func (c *lockedCaller) interrupted() []rpc.TurnInterruptParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []rpc.TurnInterruptParams
	for _, call := range c.calls {
		if params, ok := call.params.(rpc.TurnInterruptParams); ok && call.method == "turn/interrupt" {
			out = append(out, params)
		}
	}
	return out
}

func TestDoubleEscInterruptsHoweverTheBytesArrive(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		chunks []string
	}{
		{name: "two reads", chunks: []string{"\x1b", "\x1b"}},
		{name: "one read", chunks: []string{"\x1b\x1b"}},
		{name: "three reads", chunks: []string{"\x1b", "\x1b", "\x1b"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var interrupts []rpc.TurnInterruptParams
			var pending bool
			var row string
			synctest.Test(t, func(t *testing.T) {
				em := cvt.NewEmulator(100, 24)
				tmuxMode(em)
				run := startEmulatedProgram(em, em, nil)
				caller := new(lockedCaller)
				run.send(func(m *model) { m.conn.client = caller })
				run.send(resultMsg{op: "initialize", value: &rpc.InitializeResult{UserAgent: "dalgona/test", PlatformFamily: "unix"}})
				run.send(newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)))
				run.send(turnStartedMsg())
				time.Sleep(time.Second)
				synctest.Wait()
				for _, chunk := range test.chunks {
					_, _ = io.WriteString(em.InputPipe(), chunk)
					time.Sleep(400 * time.Millisecond)
					synctest.Wait()
				}
				interrupts = caller.interrupted()
				run.send(func(m *model) {
					pending = m.thread.interruptPending
					row = liveRowText(*m)
				})
				run.stop()
				time.Sleep(10 * time.Second)
				synctest.Wait()
			})
			if len(interrupts) != 1 || interrupts[0].TurnID != "turn-1" {
				t.Fatalf("turn/interrupt calls after the double Esc = %+v, want one for turn-1", interrupts)
			}
			if !pending || !strings.Contains(row, "Stopping") {
				t.Fatalf("live row %q, pending %t after the double Esc, want Stopping until the host ends the turn", row, pending)
			}
		})
	}
}

func TestAltEscCountsAsTwoEscPresses(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	entries := len(m.out.entries)
	m, command := drive(t, m, press(tea.KeyEscape, tea.ModAlt, ""))
	m = runCommand(t, m, command, "Alt+Esc sent no request")
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	if calls := interruptCalls(caller); len(calls) != 1 || calls[0] != want {
		t.Fatalf("Alt+Esc: interrupt calls %+v, want one for %+v", calls, want)
	}
	if m.thread.state != stateRunning {
		t.Fatalf("Alt+Esc: state %q after the acknowledgement, want running until the host ends the turn", m.thread.state)
	}
	if len(m.out.entries) != entries {
		t.Fatalf("Alt+Esc journaled rows, want no growth from Stopping")
	}
	assertStopping(t, m)
	if m.hint.text != "" || m.hint.pending != "" {
		t.Fatalf("hint %q pending %q after Alt+Esc, want none", m.hint.text, m.hint.pending)
	}
	m, _ = drive(t, m, turnCompleted("interrupted"))
	if m.thread.state != stateInterrupted {
		t.Fatalf("Alt+Esc: state %q after the host ended the turn, want stopped", m.thread.state)
	}
	assertNotStopping(t, m)
}

func TestAltEscAtAnIdlePromptOpensTheRewindList(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateIdle, "")
	m, command := drive(t, m, press(tea.KeyEscape, tea.ModAlt, ""))
	m = runCommand(t, m, command, "Alt+Esc at an idle prompt sent no request")
	if m.hint.pending != "" || len(caller.calls) == 0 || caller.calls[len(caller.calls)-1].method != "dalgona/thread/tree" {
		t.Fatalf("hint pending %q, calls %+v after Alt+Esc at an idle prompt, want the rewind list request", m.hint.pending, caller.calls)
	}
}
