package tui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const (
	thMarker        = "THMARKER-keepme-7f3a"
	thPendingMarker = "THPENDING-waiting-9c2b"
	thDraftMarker   = "THDRAFT-keepme"
)

func thRows(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(content, "\n")
}

func thClean(t *testing.T, text string) {
	t.Helper()
	for _, r := range text {
		if r == '\x1b' {
			t.Fatalf("visible text holds a raw escape: %q", text)
		}
		if r < 0x20 && r != '\n' {
			t.Fatalf("visible text holds a raw control %q: %q", r, text)
		}
	}
}

func thCheckFrame(t *testing.T, lines []string, width, limit int) {
	t.Helper()
	if len(lines) > limit {
		t.Fatalf("frame has %d lines, want at most %d:\n%s", len(lines), limit, strings.Join(lines, "\n"))
	}
	cellsLimit := max(1, width-1)
	for _, line := range lines {
		if strings.Contains(line, "\t") {
			t.Fatalf("line holds a tab: %q", line)
		}
		for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
			screen := screenState{method: method}
			if cells := screen.cells(line); cells > cellsLimit {
				t.Fatalf("method %v line has %d cells, want at most %d: %q", method, cells, cellsLimit, line)
			}
		}
	}
}

func thMainBudget(t *testing.T, m model, width, height int) {
	t.Helper()
	view := m.View()
	if view.AltScreen {
		t.Fatal("main screen view claims the alternate screen")
	}
	thCheckFrame(t, thRows(view.Content), width, max(0, height-1))
	thClean(t, ansi.Strip(view.Content))
}

func thReviewBudget(t *testing.T, m model, width, height int) {
	t.Helper()
	view := m.View()
	if !view.AltScreen {
		t.Fatal("review view does not use the alternate screen")
	}
	thCheckFrame(t, thRows(view.Content), width, height)
	thClean(t, ansi.Strip(view.Content))
}

func thSnapshot(m model) []string {
	texts := make([]string, 0, len(m.out.entries))
	for _, e := range m.out.entries {
		texts = append(texts, e.text)
	}
	return texts
}

func thAssertPrefix(t *testing.T, before []string, m model, step string) {
	t.Helper()
	if len(m.out.entries) < len(before) {
		t.Fatalf("%s: committed entries shrank from %d to %d", step, len(before), len(m.out.entries))
	}
	for i, want := range before {
		if got := m.out.entries[i].text; got != want {
			t.Fatalf("%s: committed entry %d was rewritten:\nwant %q\ngot  %q", step, i, want, got)
		}
	}
}

func thMarkerCount(m model, marker string) int {
	joined := strings.Join(entryTexts(m.out.entries), "")
	cleaned := strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(joined)
	return strings.Count(cleaned, marker)
}

func thAssertMarkerOnce(t *testing.T, m model, marker, step string) {
	t.Helper()
	if got := thMarkerCount(m, marker); got != 1 {
		t.Fatalf("%s: marker %q appears %d times in committed rows, want exactly once", step, marker, got)
	}
}

func thDriveAll(t *testing.T, m model, msgs []tea.Msg) model {
	t.Helper()
	for _, msg := range msgs {
		m, _ = drive(t, m, msg)
	}
	return m
}

func thPartial(t *testing.T, m model) model {
	t.Helper()
	msgs := scriptedTurnMessages()
	m = thDriveAll(t, m, msgs[:2])
	m, _ = drive(t, m, commandOutput("seq 30", thMarker))
	return thDriveAll(t, m, msgs[2:8])
}

func thNoCalls(t *testing.T, caller *fakeCaller, step string) {
	t.Helper()
	if len(caller.calls) != 0 {
		t.Fatalf("%s: unexpected RPC send %q, want none", step, caller.calls[0].method)
	}
}

func reviewWaiting(t *testing.T, m model) string {
	t.Helper()
	if m.review == nil {
		t.Fatal("the review is closed")
	}
	for line := range strings.SplitSeq(stripANSI(m.View().Content), "\n") {
		if strings.HasPrefix(line, "Review · ") {
			return line
		}
	}
	t.Fatalf("no review header in:\n%s", m.View().Content)
	return ""
}

func thCompleteInReview(t *testing.T, m model) model {
	t.Helper()
	m, _ = drive(t, m, commandOutputIn("turn-1", "seq 31", thPendingMarker))
	held := ansi.Strip(strings.Join(pendingText(m.out.pending), "\n"))
	if got := strings.Count(held, "seq 31"); got != 1 {
		t.Fatalf("held rows hold %q %d times, want exactly once:\n%s", "seq 31", got, held)
	}
	if strings.Contains(held, thPendingMarker) {
		t.Fatalf("held rows hold the pending marker before drain:\n%s", held)
	}
	if len(m.out.pending) == 0 || m.out.printing {
		t.Fatalf("completion was not held in the review: pending %d, printing %t", len(m.out.pending), m.out.printing)
	}
	if want := fmt.Sprintf("%d waiting", len(m.out.pending)); !strings.Contains(reviewWaiting(t, m), want) {
		t.Fatalf("review waiting text lacks %q:\n%s", want, reviewWaiting(t, m))
	}
	return m
}

func thCollectClose(t *testing.T, m model) (model, []string) {
	t.Helper()
	m, cmd := updateWithCommand(t, m, press(tea.KeyEscape, 0, ""))
	chunks := printedChunks(cmd)
	for range 12 {
		m, cmd = updateWithCommand(t, m, flushMsg{})
		chunks = append(chunks, printedChunks(cmd)...)
		switch {
		case m.out.settling:
			m, cmd = updateWithCommand(t, m, settledMsg{n: m.out.settleN})
			chunks = append(chunks, printedChunks(cmd)...)
		case m.out.printing:
			m, cmd = updateWithCommand(t, m, printedMsg{prints: m.anchorState().prints})
			chunks = append(chunks, printedChunks(cmd)...)
		default:
			return m, chunks
		}
	}
	return m, chunks
}

func thAssertDrainedPrint(t *testing.T, m model, chunks []string) {
	t.Helper()
	if m.review != nil {
		t.Fatal("esc did not close the review")
	}
	if len(m.out.pending) != 0 || m.out.printing || m.out.settling {
		t.Fatalf("held rows did not drain once: pending %d, printing %t, settling %t", len(m.out.pending), m.out.printing, m.out.settling)
	}
	if len(chunks) != 1 {
		t.Fatalf("drained print produced %d chunks, want exactly one", len(chunks))
	}
	printed := ansi.Strip(strings.Join(chunks, "\n"))
	if got := strings.Count(printed, "seq 31"); got != 1 {
		t.Fatalf("printed text holds %q %d times, want exactly once:\n%s", "seq 31", got, printed)
	}
	if strings.Contains(printed, thPendingMarker) {
		t.Fatalf("printed text holds the pending marker:\n%s", printed)
	}
}

func TestTerminalHistoryAppendOnceAcrossTickProfileResizeRetry(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = thPartial(t, m)
	thAssertMarkerOnce(t, m, thMarker, "scripted turn")
	before := thSnapshot(m)
	steps := []struct {
		name string
		msg  func(model) tea.Msg
	}{
		{"tick", func(m model) tea.Msg { return m.screen.spin.Tick() }},
		{"ascii profile", func(model) tea.Msg { return tea.ColorProfileMsg{Profile: colorprofile.ASCII} }},
		{"truecolor profile", func(model) tea.Msg { return tea.ColorProfileMsg{Profile: colorprofile.TrueColor} }},
		{"resize 40x12", func(model) tea.Msg { return tea.WindowSizeMsg{Width: 40, Height: 12} }},
		{"resize 32x4", func(model) tea.Msg { return tea.WindowSizeMsg{Width: 32, Height: 4} }},
		{"retry error", func(model) tea.Msg {
			return newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":true,"error":{"message":"stream reset"}}`))
		}},
		{"retry wait", func(model) tea.Msg {
			return newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":125000}`))
		}},
		{"resize back 80x24", func(model) tea.Msg { return tea.WindowSizeMsg{Width: 80, Height: 24} }},
		{"second tick", func(m model) tea.Msg { return m.screen.spin.Tick() }},
	}
	for _, step := range steps {
		m, _ = drive(t, m, step.msg(m))
		thAssertPrefix(t, before, m, step.name)
		thAssertMarkerOnce(t, m, thMarker, step.name)
		thMainBudget(t, m, m.screen.width, m.screen.height)
	}
	m = thDriveAll(t, m, scriptedTurnMessages()[8:])
	thAssertPrefix(t, before, m, "turn completion")
	thAssertMarkerOnce(t, m, thMarker, "turn completion")
	thMainBudget(t, m, 80, 24)
	thNoCalls(t, caller, "tick, profile, resize and retry detours")
}

func TestTerminalHistoryMatrixBudgetsAcrossSizes(t *testing.T) {
	t.Parallel()
	sizes := []struct{ width, height int }{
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
		{1, 2},
	}
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := newTestModel(caller, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: size.width, Height: size.height})
			thMainBudget(t, m, size.width, size.height)
			m = thPartial(t, m)
			thMainBudget(t, m, size.width, size.height)
			before := thSnapshot(m)
			for i, msg := range scriptedTurnMessages()[8:] {
				m, _ = drive(t, m, msg)
				thMainBudget(t, m, size.width, size.height)
				thAssertPrefix(t, before, m, fmt.Sprintf("message %d", i))
			}
			thAssertMarkerOnce(t, m, thMarker, "scripted turn")
			thNoCalls(t, caller, "scripted turn")
		})
	}
}

func thReviewResizes(t *testing.T, m model, before []string, anchor string, pending []string) model {
	t.Helper()
	for _, size := range []struct{ width, height int }{{40, 12}, {32, 4}, {32, 2}, {120, 40}} {
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: size.width, Height: size.height})
		if m.review == nil {
			t.Fatalf("review closed at %dx%d", size.width, size.height)
		}
		if m.review.entryKey != anchor {
			t.Fatalf("review anchor moved at %dx%d: %q, want %q", size.width, size.height, m.review.entryKey, anchor)
		}
		thReviewBudget(t, m, size.width, size.height)
		thAssertPrefix(t, before, m, "review resize")
		if got := pendingText(m.out.pending); !slices.Equal(got, pending) {
			t.Fatalf("resize to %dx%d changed held rows:\nwant %q\ngot  %q", size.width, size.height, pending, got)
		}
	}
	return m
}

func TestTerminalHistoryReviewPendingDrainOnceAcrossResizes(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	m = thDriveAll(t, m, scriptedTurnMessages()[:2])
	m, _ = drive(t, m, commandOutput("seq 30", thMarker))
	before := thSnapshot(m)
	thAssertMarkerOnce(t, m, thMarker, "before review")
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("ctrl+o did not open the review")
	}
	anchor := m.review.entryKey
	thReviewBudget(t, m, 120, 40)
	m = thCompleteInReview(t, m)
	thAssertPrefix(t, before, m, "completion held in review")
	if m.review == nil {
		t.Fatal("review closed while completion was held")
	}
	if m.review.entryKey != anchor {
		t.Fatalf("review anchor moved after completion held in review: %q, want %q", m.review.entryKey, anchor)
	}
	pending := pendingText(m.out.pending)
	m = thReviewResizes(t, m, before, anchor, pending)
	m, chunks := thCollectClose(t, m)
	thAssertDrainedPrint(t, m, chunks)
	thAssertPrefix(t, before, m, "drain after review close")
	thAssertMarkerOnce(t, m, thPendingMarker, "drain after review close")
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("ctrl+o did not reopen the review")
	}
	view := ansi.Strip(m.View().Content)
	if m.review.entryKey == anchor || !strings.Contains(view, thPendingMarker) || !strings.Contains(view, "seq 31") {
		t.Fatalf("reopened review is not the newest entry with full stdout:\n%s", view)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.review != nil {
		t.Fatal("esc did not close the reopened review")
	}
	thNoCalls(t, caller, "review pending drain")
}

func TestTerminalHistoryF6AndKeysPreserveDraftAndEntries(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = thPartial(t, m)
	before := thSnapshot(m)
	m = typeText(t, m, thDraftMarker)
	if !strings.Contains(ansi.Strip(m.View().Content), thDraftMarker) {
		t.Fatalf("draft marker is not visible:\n%s", ansi.Strip(m.View().Content))
	}
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	if !m.mouseEnabled {
		t.Fatal("F6 did not enable the mouse")
	}
	thAssertPrefix(t, before, m, "F6 on")
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	if m.mouseEnabled {
		t.Fatal("second F6 did not disable the mouse")
	}
	thAssertPrefix(t, before, m, "F6 off")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 did not open Keys")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Keys") {
		t.Fatalf("Keys overlay is not visible:\n%s", ansi.Strip(m.View().Content))
	}
	thAssertPrefix(t, before, m, "Keys open")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil {
		t.Fatal("esc did not close Keys")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), thDraftMarker) {
		t.Fatalf("draft marker lost after Keys close:\n%s", ansi.Strip(m.View().Content))
	}
	thAssertPrefix(t, before, m, "Keys close")
	thAssertMarkerOnce(t, m, thMarker, "F6 and Keys detours")
	thNoCalls(t, caller, "F6 and Keys detours")
}

func thColorModel(t *testing.T, noColor bool) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if noColor {
		m, _ = drive(t, m, tea.EnvMsg([]string{"NO_COLOR=1", "TERM=xterm-256color"}))
	}
	m, _ = drive(t, m, tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	m, _ = drive(t, m, tea.BackgroundColorMsg{Color: color.Black})
	msgs := scriptedTurnMessages()
	m = thDriveAll(t, m, msgs[:2])
	m, _ = drive(t, m, commandOutput("seq 30", thMarker))
	return m
}

func TestTerminalHistoryNoColorAndTrueColorKeepCommittedText(t *testing.T) {
	t.Parallel()
	colored := thColorModel(t, false)
	before := thSnapshot(colored)
	thAssertMarkerOnce(t, colored, thMarker, "truecolor turn")
	if !colourSGR(t, colored.View().Content) {
		t.Fatalf("truecolor frame lost its colour:\n%q", colored.View().Content)
	}
	plain := thColorModel(t, true)
	thAssertMarkerOnce(t, plain, thMarker, "no color turn")
	if colourSGR(t, plain.View().Content) {
		t.Fatalf("NO_COLOR frame holds a colour sequence:\n%q", plain.View().Content)
	}
	if got, want := entryTexts(plain.out.entries), entryTexts(colored.out.entries); !slices.Equal(got, want) {
		t.Fatalf("committed text differs between color modes:\nplain %q\ncolor %q", got, want)
	}
	colored, _ = drive(t, colored, tea.EnvMsg([]string{"NO_COLOR=1", "TERM=xterm-256color"}))
	thAssertPrefix(t, before, colored, "switch to NO_COLOR")
	if got, want := entryTexts(colored.out.entries), entryTexts(plain.out.entries); !slices.Equal(got, want) {
		t.Fatalf("committed text changed on the NO_COLOR switch:\nwant %q\ngot  %q", want, got)
	}
	thClean(t, ansi.Strip(colored.View().Content))
	thClean(t, ansi.Strip(plain.View().Content))
}
