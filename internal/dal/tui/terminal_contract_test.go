package tui

import (
	"errors"
	"fmt"
	"image/color"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/unicode/norm"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type tcSize struct{ w, h int }

type tcProfile struct {
	name  string
	env   []string
	ascii bool
}

type tcSeg struct {
	text  string
	delta int
}

var tcSizes = []tcSize{
	{160, 48},
	{120, 40},
	{80, 24},
	{60, 15},
	{40, 12},
	{32, 5},
	{32, 4},
	{32, 3},
	{32, 2},
	{32, 1},
	{1, 12},
	{1, 1},
}

const tcDraft = "한글 日本語 e\u0301 cafe \U0001F468\u200d\U0001F469\u200d\U0001F467 mixed 12345 ready"

const tcFamily = "\U0001F468\u200d\U0001F469\u200d\U0001F467"

const tcJamo = "\u1112\u1161\u11ab"

func tcWide(size tcSize, w, h int) bool {
	return size.w >= w && size.h >= h
}

func tcModel(t *testing.T, size tcSize) (model, *fakeCaller) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: size.w, Height: size.h})
	m, _ = drive(t, m, newNotification("thread/started", []byte(invThreadStarted)))
	return m, caller
}

var (
	tcSGRSeq  = regexp.MustCompile(`\A\x1b\[[0-9;:]*m\z`)
	tcLinkSeq = regexp.MustCompile(`\A\x1b\]8;(?:id=[0-9]+;|;)[^\x00-\x1f\x7f\x80-\x9f]*(?:\x07|\x1b\\)\z`)
)

func tcRows(content string) int {
	if content == "" {
		return 0
	}
	return strings.Count(content, "\n") + 1
}

func tcControl(r rune) bool {
	return r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0
}

func tcAllowedSeq(seq, rest string, n int) bool {
	if n <= 0 || n > len(rest) || seq != rest[:n] {
		return false
	}
	return tcSGRSeq.MatchString(seq) || tcLinkSeq.MatchString(seq)
}

func tcFrame(t *testing.T, method ansi.Method, stage, line string) (string, int, bool) {
	t.Helper()
	var plain strings.Builder
	var state byte
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			seq, _, n, next := method.DecodeSequenceInString(line[i:], state, nil)
			state = next
			if !tcAllowedSeq(seq, line[i:], n) {
				t.Fatalf("%s: escape at %d is not SGR or an OSC 8 hyperlink: %q", stage, i, line)
			}
			i += n
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if tcControl(r) {
			t.Fatalf("%s: control %U at %d: %q", stage, r, i, line)
		}
		plain.WriteString(line[i : i+size])
		i += size
	}
	text := plain.String()
	display := norm.NFC.String(text)
	cluster, _ := ansi.FirstGraphemeCluster(display, ansi.GraphemeWidth)
	return text, rendererCells(method, display), display != "" && cluster == display
}

func tcCheck(t *testing.T, m model, method ansi.Method, stage string) {
	t.Helper()
	view := m.View()
	limit := m.screen.height - 1
	if view.AltScreen && limit < 1 {
		limit = 1
	}
	if rows := tcRows(view.Content); rows > limit {
		t.Fatalf("%s: %dx%d main rows = %d, limit %d:\n%s", stage, m.screen.width, m.screen.height, rows, limit, view.Content)
	}
	widthLimit := max(1, m.screen.width-1)
	for line := range strings.SplitSeq(view.Content, "\n") {
		plain, cells, sole := tcFrame(t, method, stage, line)
		if cells > widthLimit && !sole {
			t.Fatalf("%s: %dx%d line has %d cells by %v, limit %d: %q", stage, m.screen.width, m.screen.height, cells, method, widthLimit, plain)
		}
	}
}

func tcCursor(t *testing.T, m model) tea.Cursor {
	t.Helper()
	if cursor := m.View().Cursor; cursor != nil {
		return *cursor
	}
	t.Fatalf("view has no cursor:\n%s", stripANSI(m.View().Content))
	return tea.Cursor{}
}

func tcSameCursor(t *testing.T, m model, want tea.Cursor, stage string) {
	t.Helper()
	if got := tcCursor(t, m); got.X != want.X || got.Y != want.Y {
		t.Fatalf("%s: cursor = (%d,%d), want (%d,%d)", stage, got.X, got.Y, want.X, want.Y)
	}
}

func tcPasteDelta(t *testing.T, m model, seg tcSeg) model {
	t.Helper()
	before := tcCursor(t, m)
	m, _ = drive(t, m, tea.PasteMsg{Content: seg.text})
	after := tcCursor(t, m)
	if after.X-before.X != seg.delta || after.Y != before.Y {
		t.Fatalf("paste %q moved caret (%d,%d)->(%d,%d), want +%d cells on its row", seg.text, before.X, before.Y, after.X, after.Y, seg.delta)
	}
	return m
}

func tcDraftWant(t *testing.T, m model, stage, want string) {
	t.Helper()
	if got := m.input.composer.Value(); got != want {
		t.Fatalf("%s: draft = %q, want %q", stage, got, want)
	}
}

func tcCaretInside(t *testing.T, m model, size tcSize, stage string) {
	t.Helper()
	content := m.View().Content
	if content == "" {
		return
	}
	if cursor := m.View().Cursor; cursor == nil || cursor.X >= size.w || cursor.Y >= tcRows(content) {
		t.Fatalf("%s: %dx%d cursor %+v outside %d rows", stage, size.w, size.h, cursor, tcRows(content))
	}
}

func tcNoTurnStart(t *testing.T, caller *fakeCaller) {
	t.Helper()
	for _, call := range caller.calls {
		if call.method == "turn/start" {
			t.Fatalf("navigation sent a prompt: %#v", call.params)
		}
	}
}

func tcASCIIChrome(t *testing.T, m model, authored string) {
	t.Helper()
	allowed := map[rune]int{}
	for _, r := range authored {
		if r >= 0x80 {
			allowed[r]++
		}
	}
	for _, r := range stripANSI(m.View().Content) {
		if r < 0x80 {
			continue
		}
		if allowed[r] == 0 {
			t.Fatalf("non-ASCII chrome %q beyond authored %q:\n%s", r, authored, stripANSI(m.View().Content))
		}
		allowed[r]--
	}
}

func tcMatrixSettings(t *testing.T, m model, size tcSize) model {
	t.Helper()
	m = typeText(t, m, "/")
	tcCheck(t, m, m.screen.method, "slash")
	if tcWide(size, 40, 12) {
		assertContains(t, stripANSI(m.View().Content), "/model", "/resume")
	}
	m, _ = drive(t, m, press(tea.KeyBackspace, 0, ""))
	m = typeText(t, m, "/settings")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.settings == nil {
		t.Fatalf("%dx%d: /settings did not open Settings", size.w, size.h)
	}
	tcCheck(t, m, m.screen.method, "settings")
	if tcWide(size, 40, 12) {
		assertContains(t, stripANSI(m.View().Content), "Settings", "Approval", "Esc close")
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.settings != nil {
		t.Fatalf("%dx%d: Esc did not close Settings", size.w, size.h)
	}
	return m
}

func tcMatrixDraftKeys(t *testing.T, m model, size tcSize) model {
	t.Helper()
	draft := tcDraft
	if size.w < 32 {
		draft = "abc xyz"
	}
	m = typeText(t, m, draft)
	tcCheck(t, m, m.screen.method, "prompt")
	tcDraftWant(t, m, "prompt", draft)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatalf("%dx%d: F1 did not open Keys", size.w, size.h)
	}
	tcCheck(t, m, m.screen.method, "keys")
	if tcWide(size, 40, 12) {
		assertContains(t, stripANSI(m.View().Content), "Keys", "Esc close")
	}
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help != nil {
		t.Fatalf("%dx%d: F1 did not close Keys", size.w, size.h)
	}
	tcDraftWant(t, m, "keys closed", draft)
	return m
}

func tcMatrixAt(t *testing.T, size tcSize) {
	t.Helper()
	m, caller := tcModel(t, size)
	tcCheck(t, m, m.screen.method, "idle")
	m = tcMatrixSettings(t, m, size)
	m = tcMatrixDraftKeys(t, m, size)
	m.rememberThreadTitle("parent-1", "Parent Release Audit")
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{
		ID: "child-1", Name: "Worker", ParentThreadID: "parent-1",
		Status: rpc.ThreadStatus{Type: "idle"},
	}}})
	tcCheck(t, m, m.screen.method, "child")
	if tcWide(size, 40, 12) {
		assertContains(t, stripANSI(m.View().Content), "Back to", "Alt+B")
	}
	tcNoTurnStart(t, caller)
}

func TestTerminalMatrixBoundsAtEverySizeAndSurface(t *testing.T) {
	t.Parallel()
	for _, size := range tcSizes {
		tcMatrixAt(t, size)
	}
}

func tcProfileChrome(t *testing.T, m model, wantPrompt string) {
	t.Helper()
	assertContains(t, stripANSI(m.View().Content), wantPrompt)
	ascii := strings.HasPrefix(wantPrompt, ">")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	tcCheck(t, m, m.screen.method, "profile keys")
	assertContains(t, stripANSI(m.View().Content), "Keys")
	if ascii {
		tcASCIIChrome(t, m, tcDraft)
	}
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	m.executeSlash("settings", "")
	m = settleFrames(m)
	tcCheck(t, m, m.screen.method, "profile settings")
	assertContains(t, stripANSI(m.View().Content), "Settings")
	if ascii {
		tcASCIIChrome(t, m, tcDraft)
	}
}

func tcProfileColour(t *testing.T, m model, profile tcProfile) model {
	t.Helper()
	if profile.name == "unicode" || profile.name == "nocolor" {
		m, _ = drive(t, m, tea.BackgroundColorMsg{Color: color.Black})
	}
	if profile.name == "nocolor" && colourSGR(t, m.View().Content) {
		t.Fatalf("NO_COLOR kept a colour sequence in %q", m.View().Content)
	}
	if profile.name == "unicode" && !colourSGR(t, m.View().Content) {
		t.Fatalf("TrueColor after the background reply emitted no colour:\n%s", m.View().Content)
	}
	return m
}

func tcProfileRun(t *testing.T, profile tcProfile, size tcSize) {
	t.Helper()
	m, caller := tcModel(t, size)
	m, _ = drive(t, m, tea.EnvMsg(profile.env))
	m, _ = drive(t, m, tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	m = tcProfileColour(t, m, profile)
	m = typeText(t, m, tcDraft)
	tcCheck(t, m, m.screen.method, profile.name+" prompt")
	if profile.ascii {
		tcASCIIChrome(t, m, tcDraft)
	}
	if size.w >= 40 {
		prompt := "› 한글"
		if profile.ascii {
			prompt = "> 한글"
		}
		tcProfileChrome(t, m, prompt)
	}
	tcNoTurnStart(t, caller)
}

func TestTerminalMatrixProfilesKeepASCIIChromeAndBounds(t *testing.T) {
	t.Parallel()
	profiles := []tcProfile{
		{"dumb", []string{"TERM=dumb", "LANG=C"}, true},
		{"dumb-utf8", []string{"TERM=dumb", "LANG=C.UTF-8"}, true},
		{"linux", []string{"TERM=linux", "LANG=C"}, true},
		{"unicode", []string{"TERM=xterm-256color", "LANG=C.UTF-8"}, false},
		{"xterm-c", []string{"TERM=xterm-256color", "LANG=C"}, true},
		{"nocolor", []string{"TERM=xterm-256color", "LANG=C.UTF-8", "NO_COLOR=1"}, false},
	}
	for _, profile := range profiles {
		for _, size := range []tcSize{{40, 12}, {32, 3}} {
			tcProfileRun(t, profile, size)
		}
	}
}

func TestTerminalMatrixMotionEnvControlsCursorBlink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		env   []string
		blink bool
	}{
		{"ordinary", []string{"TERM=xterm-256color", "LANG=C.UTF-8"}, true},
		{"reduced", []string{"TERM=xterm-256color", "LANG=C.UTF-8", "DAL_NO_MOTION=1"}, false},
	} {
		m, _ := tcModel(t, tcSize{40, 12})
		m, _ = drive(t, m, tea.EnvMsg(tc.env))
		view := m.View()
		if view.Cursor == nil || view.Cursor.Blink != tc.blink {
			t.Fatalf("%s: cursor = %+v, want blink %v", tc.name, view.Cursor, tc.blink)
		}
		tcCheck(t, m, m.screen.method, tc.name)
	}
}

func TestTerminalMatrixWidthMethodsKeepClustersInsideBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method ansi.Method
		report tea.ModeReportMsg
		fam    int
	}{
		{ansi.GraphemeWidth, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet}, 2},
		{ansi.WcWidth, tea.ModeReportMsg{Mode: ansi.ModeInsertReplace, Value: ansi.ModeSet}, 6},
	} {
		m, _ := tcModel(t, tcSize{40, 12})
		m, _ = drive(t, m, tc.report)
		if m.screen.method != tc.method {
			t.Fatalf("report %v: method = %v, want %v", tc.report, m.screen.method, tc.method)
		}
		draft := ""
		for _, seg := range []tcSeg{{"ab", 2}, {tcFamily, tc.fam}, {"e\u0301 ", 2}, {tcJamo, 2}, {" 한글 日本語 끝", 15}} {
			m = tcPasteDelta(t, m, seg)
			draft += seg.text
		}
		tcDraftWant(t, m, "width draft", draft)
		tcCheck(t, m, tc.method, "cluster draft")
		before := tcCursor(t, m)
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 32, Height: 5})
		tcCheck(t, m, tc.method, "cluster draft at 32x5")
		tcDraftWant(t, m, "width draft at 32x5", draft)
		tcSameCursor(t, m, before, "width draft at 32x5")
	}
}

func TestTerminalMatrixCaretAndDraftSurviveTinyResize(t *testing.T) {
	t.Parallel()
	m, caller := tcModel(t, tcSize{80, 24})
	m, _ = drive(t, m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet})
	draft := ""
	for _, seg := range []tcSeg{{"한", 2}, {"글", 2}, {" ", 1}, {"e\u0301", 1}, {"ab", 2}} {
		m = tcPasteDelta(t, m, seg)
		draft += seg.text
	}
	plain := stripANSI(m.View().Content)
	row, col := -1, 0
	for i, line := range strings.Split(plain, "\n") {
		if at := strings.Index(line, draft); at >= 0 {
			row = i
			col = ansi.GraphemeWidth.StringWidth(line[:at]) + ansi.GraphemeWidth.StringWidth(draft)
			break
		}
	}
	if row < 0 {
		t.Fatalf("draft %q not found in view:\n%s", draft, plain)
	}
	if got := tcCursor(t, m); got.X != col || got.Y != row {
		t.Fatalf("cursor = (%d,%d), want (%d,%d) after draft %q in view:\n%s", got.X, got.Y, col, row, draft, plain)
	}
	want := tcCursor(t, m)
	m = tcPasteDelta(t, m, tcSeg{"xy", 2})
	draft += "xy"
	m, _ = drive(t, m, press(tea.KeyLeft, 0, ""))
	m, _ = drive(t, m, press(tea.KeyLeft, 0, ""))
	tcSameCursor(t, m, want, "caret before xy")
	for _, size := range []tcSize{{32, 1}, {32, 2}, {32, 3}, {32, 5}, {1, 4}, {40, 12}} {
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: size.w, Height: size.h})
		tcCheck(t, m, ansi.GraphemeWidth, "tiny resize")
		tcDraftWant(t, m, "tiny resize", draft)
		tcCaretInside(t, m, size, "tiny resize")
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	tcCheck(t, m, ansi.GraphemeWidth, "restored")
	tcDraftWant(t, m, "restored", draft)
	tcSameCursor(t, m, want, "restored caret")
	assertContains(t, stripANSI(m.View().Content), "한글")
	tcNoTurnStart(t, caller)
}

func TestTerminalMatrixTicksProfilesAndResizeKeepHistory(t *testing.T) {
	t.Parallel()
	m, _ := tcModel(t, tcSize{80, 24})
	m, _ = drive(t, m, newNotification("turn/started", []byte(invTurnStarted)))
	m, _ = drive(t, m, commandOutput("seq 3", "one\ntwo 한글"))
	before := slices.Clone(m.out.entries)
	if len(before) == 0 {
		t.Fatal("completed command committed no history")
	}
	steps := []tea.Msg{
		spinner.TickMsg{},
		tea.EnvMsg{"TERM=dumb", "LANG=C"},
		tea.EnvMsg{"TERM=xterm-256color", "LANG=C.UTF-8"},
		tea.ColorProfileMsg{Profile: colorprofile.ASCII},
		tea.ColorProfileMsg{Profile: colorprofile.TrueColor},
		tea.WindowSizeMsg{Width: 40, Height: 12},
		tea.WindowSizeMsg{Width: 32, Height: 3},
		tea.WindowSizeMsg{Width: 1, Height: 4},
		tea.WindowSizeMsg{Width: 80, Height: 24},
		press(tea.KeyF6, 0, ""),
		press(tea.KeyF6, 0, ""),
	}
	for _, step := range steps {
		m, _ = drive(t, m, step)
		tcCheck(t, m, m.screen.method, "history step")
		if !invExtends(before, m.out.entries) {
			t.Fatalf("step %T rewrote committed history:\nbefore %v\nafter %v", step, before, m.out.entries)
		}
	}
	if got := m.View().MouseMode; got != tea.MouseModeNone {
		t.Fatalf("two F6 presses left mouse mode %v, want none", got)
	}
}

func tcPressNoAnswer(t *testing.T, m model, answer chan requestAnswer, key rune) model {
	t.Helper()
	m, _ = drive(t, m, press(key, 0, string(key)))
	if len(answer) != 0 {
		t.Fatalf("hidden key %q answered an approval", key)
	}
	return m
}

func tcApprovalDecision(t *testing.T, m model, answer chan requestAnswer, size tcSize, draft string) model {
	t.Helper()
	if size.h >= 12 {
		m = armModel(m)
		if !strings.Contains(stripANSI(m.View().Content), "y accept") {
			m = reviewToEnd(t, m)
			m = armModel(m)
		}
		tcCheck(t, m, m.screen.method, "approval visible")
		assertContains(t, stripANSI(m.View().Content), "y accept", "n decline")
		m, _ = drive(t, m, press('y', 0, "y"))
		if got := answerJSON(t, answer); got != `{"decision":"accept"}` {
			t.Fatalf("visible armed y answered %s", got)
		}
		return m
	}
	m = armModel(m)
	for _, key := range []rune{'y', 'a'} {
		m = tcPressNoAnswer(t, m, answer, key)
		tcDraftWant(t, m, "hidden approval key", draft)
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	tcCheck(t, m, m.screen.method, "approval grown")
	m = armModel(m)
	assertContains(t, stripANSI(m.View().Content), "y accept", "n decline", "$ go test ./...", "Sandbox workspace-write")
	m, _ = drive(t, m, press('y', 0, "y"))
	if got := answerJSON(t, answer); got != `{"decision":"accept"}` {
		t.Fatalf("visible armed y after resize answered %s", got)
	}
	return m
}

func tcApprovalAt(t *testing.T, size tcSize) {
	t.Helper()
	const draft = "keep this draft"
	m, caller := tcModel(t, size)
	answer := make(chan requestAnswer, 1)
	m = typeText(t, m, draft)
	m, _ = drive(t, m, commandApprovalRequest(answer))
	tcCheck(t, m, m.screen.method, "approval open")
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	tcDraftWant(t, m, "approval tab to card", draft)
	m = tcApprovalDecision(t, m, answer, size, draft)
	tcDraftWant(t, m, "approval answered", draft)
	tcNoTurnStart(t, caller)
}

func TestTerminalMatrixApprovalGuardAtTinyHeights(t *testing.T) {
	t.Parallel()
	for _, size := range []tcSize{{32, 3}, {32, 2}, {32, 1}, {40, 12}} {
		tcApprovalAt(t, size)
	}
}

func TestTerminalMatrixF6GatesMouseApproval(t *testing.T) {
	t.Parallel()
	m, _ := tcModel(t, tcSize{40, 12})
	if got := m.View().MouseMode; got != tea.MouseModeNone {
		t.Fatalf("initial mouse mode = %v, want none", got)
	}
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(answer))
	m = armModel(m)
	m, _ = drive(t, m, clickText(t, m, "n decline"))
	if len(answer) != 0 || m.mousePending.key != 0 {
		t.Fatal("click without F6 staged an approval decision")
	}
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	if got := m.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Fatalf("after F6 mouse mode = %v, want cell motion", got)
	}
	click := clickText(t, m, "n decline")
	m, _ = drive(t, m, click)
	if len(answer) != 0 || m.mousePending.key == 0 {
		t.Fatal("first F6 click did not stage the decision")
	}
	m, _ = drive(t, m, click)
	if got := answerJSON(t, answer); got != `{"decision":"decline"}` {
		t.Fatalf("second F6 click answered %s, want decline", got)
	}
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	if got := m.View().MouseMode; got != tea.MouseModeNone {
		t.Fatalf("second F6 left mouse mode %v, want none", got)
	}
}

func tcReviewAt(t *testing.T, size tcSize) {
	t.Helper()
	m := reviewModel(t, size.w, 30)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: size.w, Height: size.h})
	draft := "abc still here"
	if size.w >= 32 {
		draft = "한글 still here"
	}
	m = typeText(t, m, draft)
	before := slices.Clone(m.out.entries)
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	if !m.View().AltScreen {
		t.Fatalf("%dx%d: Ctrl+O did not open the alternate screen", size.w, size.h)
	}
	tcCheck(t, m, m.screen.method, "review open")
	if tcWide(size, 40, 4) {
		assertContains(t, stripANSI(m.View().Content), "Esc close")
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 32, Height: 2})
	if !m.View().AltScreen {
		t.Fatalf("%dx%d: resize to 32x2 left the alternate screen", size.w, size.h)
	}
	tcCheck(t, m, m.screen.method, "review resized")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.View().AltScreen {
		t.Fatalf("%dx%d: Esc did not leave the alternate screen", size.w, size.h)
	}
	tcCheck(t, m, m.screen.method, "review closed")
	tcDraftWant(t, m, "review closed", draft)
	if !invExtends(before, m.out.entries) {
		t.Fatalf("%dx%d: review rewrote committed history", size.w, size.h)
	}
}

func TestTerminalMatrixReviewAltScreenKeepsDraftAndHistory(t *testing.T) {
	t.Parallel()
	for _, size := range []tcSize{{40, 12}, {32, 5}, {32, 3}, {32, 1}, {1, 4}} {
		tcReviewAt(t, size)
	}
}

func TestTerminalMatrixLateNerdReplyChangesChromeWithinBudget(t *testing.T) {
	t.Parallel()
	m := probingKittyModel(t)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if got := bandItem(m, "approval"); got != "✓" {
		t.Fatalf("before reply approval item = %q, want unicode check", got)
	}
	m, _ = drive(t, m, tea.CapabilityMsg{Content: "Tc"})
	if got := bandItem(m, "approval"); got != "✓" {
		t.Fatalf("unrelated reply changed approval item to %q", got)
	}
	m, _ = drive(t, m, tea.CapabilityMsg{Content: nerdReply})
	if got := bandItem(m, "approval"); got != "\U000f167a" {
		t.Fatalf("late nerd reply approval item = %q, want nerd glyph", got)
	}
	tcCheck(t, m, ansi.GraphemeWidth, "nerd")
	tcCheck(t, m, ansi.WcWidth, "nerd wc")
	ascii := bandModel("/work/ws")
	ascii.screen.iconsSetting = "auto"
	ascii, _ = drive(t, ascii, tea.WindowSizeMsg{Width: 80, Height: 24})
	ascii, _ = drive(t, ascii, tea.EnvMsg{"TERM=dumb", "LANG=C", "KITTY_WINDOW_ID=1"})
	ascii, _ = drive(t, ascii, tea.CapabilityMsg{Content: nerdReply})
	if got := bandItem(ascii, "approval"); got != "A" {
		t.Fatalf("ASCII terminal late reply approval item = %q, want A", got)
	}
	tcCheck(t, ascii, ascii.screen.method, "ascii late reply")
}

func tcKeyDifferences(rows []keyHelp, machine bool, chords []keyChord) []string {
	balance := make(map[string]int)
	for _, row := range rows {
		balance[row.group+":"+row.keys]++
	}
	expect := func(group, keys string) {
		for key := range strings.FieldsSeq(keys) {
			balance[group+":"+key]--
		}
	}
	expect("Compose", `Enter Enter Enter Shift+Enter Ctrl+J Up Down Left Right Home Ctrl+A End Ctrl+E Alt+Left Alt+Right Backspace Delete Ctrl+W Ctrl+K Ctrl+U Ctrl+- Ctrl+_ Ctrl+Shift+- Ctrl+^ Ctrl+Shift+6 Tab Ctrl+V Alt+B Esc ! !! / //text @ ? F1`)
	balance[`Compose:\ then Enter`]--
	expect("Turn", "Esc Esc Esc Esc Esc Alt+Esc Ctrl+C Ctrl+C Ctrl+Z Alt+Q DAL_NO_MOTION=1")
	expect("Panels", "Up Ctrl+P Down Ctrl+N PgUp PgDn Enter Esc Esc Esc Esc Esc F1 ? / /exit Ctrl+C Left Right Left Right Ctrl+T Backspace Delete Delete Delete Tab Tab Text Up Down Tab Enter Esc Up Down PgUp PgDn Esc Esc j k F6")
	expect("Approval", "y a n Esc Tab Tab Esc Enter Ctrl+V Up Down ?")
	expect("Questions", "Up k Down j Tab Right l Shift+Tab Left h Enter Space 1-9 s Esc Enter s Esc Up Down Enter Esc Esc ?")
	expect("Questions", "Tab Down Shift+Tab Up Enter Right Space 1-9 s y n n a o e p d ? Enter e Enter Tab Down Shift+Tab Up Esc Esc Esc Left Enter Esc p d Enter Enter Enter Esc")
	expect("Questions", "Tab Shift+Tab Ctrl+Enter Alt+Enter Ctrl+U Home End Backspace Delete Left Right PgUp PgDn Up Down Tab Esc Enter")
	expect("Review", "Up k Down j PgUp PgDn Home g End G [ ] m Esc q /")
	expect("Settings", "Up Down Enter Esc Left Right Space Space 0-9 Backspace Ctrl+U Tab")
	if machine {
		expect("Machines", "Up Ctrl+P Down Ctrl+N Enter c d a p Esc Esc Ctrl+C / Enter Esc Text Backspace Delete Left Right")
	}
	for _, chord := range chords {
		for _, group := range tcActionGroups(chord.id, machine) {
			expect(group, chord.label)
		}
	}
	var diff []string
	for key, delta := range balance {
		if delta != 0 {
			diff = append(diff, fmt.Sprintf("%s %+d", key, delta))
		}
	}
	slices.Sort(diff)
	return diff
}

func tcActionGroups(id keyAction, machine bool) []string {
	switch id {
	case keyReview:
		return []string{"Turn", "Review", "Approval"}
	case keyQueueFollowup:
		return []string{"Compose", "Approval"}
	case keyMachines:
		if machine {
			return []string{"Machines", "Machines"}
		}
		return nil
	case keyEditor:
		if machine {
			return nil
		}
		fallthrough
	case keyCycleMode, keyHistory, keyRecallQueued:
		return []string{"Compose"}
	}
	panic("unknown key action: " + string(id))
}

func TestTerminalMatrixEffectiveKeys(t *testing.T) {
	t.Parallel()
	remapped := []keyChord{
		{"cycle_mode", keyCycleMode, "F2", press(tea.KeyF2, 0, "")},
		{"queue_followup", keyQueueFollowup, "F3", press(tea.KeyF3, 0, "")},
		{"history", keyHistory, "F4", press(tea.KeyF4, 0, "")},
		{"recall_queued", keyRecallQueued, "F5", press(tea.KeyF5, 0, "")},
		{"review", keyReview, "F7", press(tea.KeyF7, 0, "")},
		{"editor", keyEditor, "F8", press(tea.KeyF8, 0, "")},
		{"machines", keyMachines, "F9", press(tea.KeyF9, 0, "")},
	}
	for _, chords := range [][]keyChord{defaultChords, remapped} {
		raw := make(map[string]string)
		for _, chord := range chords {
			raw[chord.wire] = chord.label
		}
		keys := mustResolve(t, raw)
		plain, _ := keyMachinePlain(t, keys, "")
		mm, set := keyMachineCapable(t, keys)
		tcCheckKeyRows(t, plain.visibleKeyRows(), false, chords)
		tcCheckKeyRows(t, mm.active.model.visibleKeyRows(), true, chords)
		events := make(map[keyAction]tea.KeyPressMsg)
		for _, chord := range chords {
			events[chord.id] = chord.msg
		}
		tcDispatchKeys(t, keys, mm, events)
		assertNoMachineActions(t, set.actions)
	}
}

func tcCheckKeyRows(t *testing.T, rows []keyHelp, machine bool, chords []keyChord) {
	t.Helper()
	if diff := tcKeyDifferences(rows, machine, chords); len(diff) != 0 {
		t.Fatalf("machine=%t effective Keys extra (+) or missing (-): %v", machine, diff)
	}
	withoutUndo := slices.DeleteFunc(slices.Clone(rows), func(row keyHelp) bool {
		return row.group == "Compose" && row.keys == "Ctrl+_"
	})
	diff := tcKeyDifferences(withoutUndo, machine, chords)
	if !slices.Equal(diff, []string{"Compose:Ctrl+_ -1"}) {
		t.Fatalf("removed supported undo row: got %v", diff)
	}
	t.Logf("negative control rejected: %v", diff)
}

func tcDispatchKeys(t *testing.T, keys keymap, mm *machineModel, events map[keyAction]tea.KeyPressMsg) {
	t.Helper()
	tcMachineAliases(t, mm, events[keyMachines])
	m, _ := keyMachinePlain(t, keys, "draft")
	m, _ = drive(t, m, events[keyEditor])
	assertContains(t, m.notice, "set $EDITOR")
	m, _ = drive(t, m, events[keyHistory])
	if m.list == nil || m.list.kind != historyKind {
		t.Fatal("history chord did not open history")
	}
	m = keyDispatchReviewModel(t, keys)
	m, _ = drive(t, m, events[keyReview])
	if !m.View().AltScreen {
		t.Fatal("review chord did not open review")
	}
	m = keyDispatchModel(t, new(fakeCaller), keys, t.TempDir())
	m.thread.approvalMode = "ask"
	m.thread.sandbox = "workspace-write"
	m.setPref("approval", "ask")
	m, _ = drive(t, m, events[keyCycleMode])
	if m.thread.approvalMode != "auto" {
		t.Fatalf("cycle mode produced %q, want auto", m.thread.approvalMode)
	}
	m = keyDispatchRunning(t, new(fakeCaller), keys)
	m = typeText(t, m, "draft")
	m, _ = drive(t, m, events[keyQueueFollowup])
	keyDispatchQueue(t, m, []string{"draft"})
	assertDraft(t, m, "queue", "", 0)
	m, _ = drive(t, m, events[keyRecallQueued])
	keyDispatchQueue(t, m, nil)
	assertDraft(t, m, "recall", "draft", 5)
}

func tcMachineAliases(t *testing.T, mm *machineModel, toggle tea.KeyPressMsg) {
	t.Helper()
	machineKeysPress(mm, toggle)
	if mm.panel == nil {
		t.Fatal("Machines did not open")
	}
	for _, pair := range [][2]tea.KeyPressMsg{
		{press(tea.KeyDown, 0, ""), press(tea.KeyUp, 0, "")},
		{press('n', tea.ModCtrl, ""), press('p', tea.ModCtrl, "")},
	} {
		machineKeysPress(mm, pair[0])
		assertMachineCursor(t, mm, 1)
		machineKeysPress(mm, pair[1])
		assertMachineCursor(t, mm, 0)
	}
	machineKeysPress(mm, toggle)
	if mm.panel != nil {
		t.Fatal("Machines did not close")
	}
	assertMachineDraftKept(t, mm, "capable draft")
}

func TestTerminalMatrixPhysicalEditingAliases(t *testing.T) {
	t.Parallel()
	for _, undo := range []tea.KeyPressMsg{press('-', tea.ModCtrl, ""), press('_', tea.ModCtrl, ""), press('-', tea.ModCtrl|tea.ModShift, "")} {
		for _, redo := range []tea.KeyPressMsg{press('^', tea.ModCtrl, ""), press('6', tea.ModCtrl|tea.ModShift, "")} {
			m, _ := corpusModel(t)
			m = typeText(t, m, "ab")
			m = pressKeys(t, m, press('a', tea.ModCtrl, ""), press(tea.KeyDelete, 0, ""))
			assertDraft(t, m, "delete", "b", 0)
			m, _ = drive(t, m, undo)
			assertDraft(t, m, undo.String(), "ab", 0)
			m, _ = drive(t, m, redo)
			assertDraft(t, m, redo.String(), "b", 0)
		}
	}
	for _, newline := range []tea.KeyPressMsg{press('j', tea.ModCtrl, ""), press(tea.KeyEnter, tea.ModShift, "")} {
		m, _ := corpusModel(t)
		m = typeText(t, m, "ab")
		m = pressKeys(t, m, press(tea.KeyHome, 0, ""), press('e', tea.ModCtrl, ""), newline)
		assertDraft(t, m, newline.String(), "ab\n", 3)
	}
	m, _ := corpusModel(t)
	m = shellType(t, m, "!!")
	if !m.input.shellExcluded || m.promptGlyph() != "!!" {
		t.Fatal("second ! did not exclude shell output")
	}
	m, _ = drive(t, m, press(tea.KeyEsc, 0, ""))
	if m.input.shellExcluded || m.promptGlyph() == "!" {
		t.Fatal("Esc retained shell mode")
	}
}

func TestTerminalMatrixQueuedAskExpiryAcrossReconnect(t *testing.T) {
	t.Parallel()
	now := time.Date(2040, 1, 1, 12, 0, 0, 0, time.UTC)
	m := newTestModel(new(fakeCaller), Options{})
	m.conn.clock = func() time.Time { return now }
	m.conn.product = "dal"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, queuedApproval("host", "script", make(chan requestAnswer, 1)))
	first := make(chan requestAnswer, 1)
	offer := questionRequest(first, askBatchInput(t))
	offer.receivedAt = now
	m, _ = drive(t, m, offer)
	if len(m.approvals) != 2 {
		t.Fatal("Ask not queued behind approval")
	}
	root, err := newMachineModel(localCatalog{}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	root.active.model = m
	now = now.Add(251 * time.Second)
	root.Update(MachinePhase{Link: localLink(), Phase: "offline", Err: errors.New("EOF")})
	assertErrorAnswer(t, "disconnected Ask", first)
	fresh := Link{Endpoint: localMachineID, Generation: 2}
	root.Update(MachinePhase{Link: fresh, Phase: "connected"})
	answer := make(chan requestAnswer, 1)
	offer.answer = answer
	root.Update(machineMsg{link: fresh, body: offer})
	askScreen(t, root.active.model, "Storage", "0:01")
	now = now.Add(time.Second)
	root.active.model = askKeys(t, root.active.model, "enter", "enter", "s", "enter")
	assertAskWaiting(t, root.active.model)
	assertQuestionUnsent(t, answer)
	snapshot := resumedTurn()
	seq := root.active.model.pendingState().seq
	snapshot.resumeSeq = seq
	root.Update(machineMsg{link: fresh, body: resultMsg{op: "resumed", seq: seq, value: snapshot}})
	for range 2 {
		root.Update(machineMsg{link: fresh, body: requestResolved("t1", "req-1", "timedOut")})
		if len(root.active.model.approvals) != 0 || root.active.model.notice != "Question timed out" {
			t.Fatalf("timeout left %d cards, notice %q", len(root.active.model.approvals), root.active.model.notice)
		}
		assertQuestionUnsent(t, answer)
	}
}
