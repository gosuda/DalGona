package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type keysReviewSnapshot struct {
	state    *reviewState
	index    int
	top      reviewPos
	entryKey string
	entries  []string
	pending  []string
	paint    string
}

func keysReviewModel(t *testing.T, width, height int) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	m = rawUpdate(t, m, reviewThreadStarted())
	for _, name := range []string{"alpha", "beta", "gamma"} {
		m = rawUpdate(t, m, commandOutput(name, numberedOutput(60)))
		m = settleFrames(m)
	}
	return m
}

func keysPendingTexts(m model) []string {
	texts := make([]string, 0, len(m.out.pending))
	for _, row := range m.out.pending {
		texts = append(texts, row.text)
	}
	return texts
}

func captureKeysReview(m model) keysReviewSnapshot {
	return keysReviewSnapshot{
		state:    m.review,
		index:    m.review.index,
		top:      m.review.top,
		entryKey: m.review.entryKey,
		entries:  entryTexts(m.out.entries),
		pending:  keysPendingTexts(m),
		paint:    m.View().Content,
	}
}

func assertKeysReviewState(t *testing.T, m model, want keysReviewSnapshot) {
	t.Helper()
	if m.review != want.state {
		t.Fatalf("Keys replaced the live review state: got %p, want %p", m.review, want.state)
	}
	if m.review.index != want.index || m.review.top != want.top || m.review.entryKey != want.entryKey {
		t.Fatalf("Keys moved the hidden review: index %d (want %d), top %+v (want %+v), entry %q (want %q)",
			m.review.index, want.index, m.review.top, want.top, m.review.entryKey, want.entryKey)
	}
	if !slices.Equal(entryTexts(m.out.entries), want.entries) {
		t.Fatalf("Keys changed immutable review rows:\ngot  %q\nwant %q", entryTexts(m.out.entries), want.entries)
	}
	if !slices.Equal(keysPendingTexts(m), want.pending) {
		t.Fatalf("Keys changed pending rows:\ngot  %q\nwant %q", keysPendingTexts(m), want.pending)
	}
}

func assertKeysReviewPaint(t *testing.T, m model, want keysReviewSnapshot) {
	t.Helper()
	if got := m.View().Content; got != want.paint {
		t.Fatalf("review paint after Keys differs from the paint before Keys:\nbefore:\n%s\nafter:\n%s", want.paint, got)
	}
}

func keysGroupLineShown(content, group string) bool {
	for line := range strings.SplitSeq(stripANSI(content), "\n") {
		if strings.Trim(line, " \t│┃|") == group {
			return true
		}
	}
	return false
}

func assertKeysShownOverReview(t *testing.T, m model, group string) {
	t.Helper()
	if m.help == nil {
		t.Fatal("F1 did not open Keys over Review")
	}
	view := m.View()
	if !view.AltScreen {
		t.Fatal("Keys over Review left the alternate screen")
	}
	content := stripANSI(view.Content)
	if got := strings.Count(content, "Keys"); got != 1 {
		t.Fatalf("Keys title appears %d times over Review, want exactly once:\n%s", got, content)
	}
	if !keysGroupLineShown(content, group) {
		t.Fatalf("Keys over Review does not start at the %s group:\n%s", group, content)
	}
}

func assertKeysClosedOverReview(t *testing.T, m model) {
	t.Helper()
	if m.help != nil {
		t.Fatal("Keys stayed open over Review")
	}
	if m.review == nil {
		t.Fatal("closing Keys closed the underlying Review")
	}
}

func keysScrollHelpOverReview(t *testing.T, m model, want keysReviewSnapshot) model {
	t.Helper()
	for _, key := range []tea.KeyPressMsg{
		press('j', 0, "j"), press(']', 0, "]"), press('G', 0, "G"), press('m', 0, "m"),
	} {
		m = rawUpdate(t, m, key)
		assertKeysReviewState(t, m, want)
		if m.help == nil {
			t.Fatalf("review key %q closed Keys instead of staying covered", key.String())
		}
	}
	scroll := m.help.scroll
	m.mouseEnabled = true
	m = rawUpdate(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 2, Y: clickText(t, m, "Keys").Y})
	assertKeysReviewState(t, m, want)
	if m.help == nil || m.help.scroll <= scroll {
		t.Fatalf("wheel over Keys did not scroll Keys or leaked to Review: scroll did not pass %d", scroll)
	}
	scroll = m.help.scroll
	m = rawUpdate(t, m, press(tea.KeyDown, 0, ""))
	assertKeysReviewState(t, m, want)
	if m.help == nil || m.help.scroll <= scroll {
		t.Fatalf("down over Keys did not scroll Keys or leaked to Review: scroll did not pass %d", scroll)
	}
	return m
}

func keysNavigateReviewAfterClose(t *testing.T, m model, want keysReviewSnapshot) {
	t.Helper()
	m = rawUpdate(t, m, press(']', 0, "]"))
	if m.review == nil || m.review.index != want.index+1 {
		t.Fatalf("review navigation after Keys gave wrong index, want %d", want.index+1)
	}
	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	if m.review != nil || m.View().AltScreen {
		t.Fatal("Esc after Keys did not close the restored Review")
	}
}

func TestKeysF1OverReviewPreservesEntryScrollPendingAndPaint(t *testing.T) {
	t.Parallel()
	m := keysReviewModel(t, 80, 24)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("setup: ctrl+o did not open Review")
	}
	m = rawUpdate(t, m, press('[', 0, "["))
	for range 3 {
		m = rawUpdate(t, m, press(tea.KeyDown, 0, ""))
	}
	m = rawUpdate(t, m, commandOutput("held", "held-output-line"))
	if len(m.out.pending) == 0 {
		t.Fatal("setup: no explicit pending row was held behind Review")
	}
	want := captureKeysReview(m)
	m = rawUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyF1})
	assertKeysShownOverReview(t, m, "Review")
	assertKeysReviewState(t, m, want)
	m = keysScrollHelpOverReview(t, m, want)
	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	assertKeysClosedOverReview(t, m)
	assertKeysReviewState(t, m, want)
	assertKeysReviewPaint(t, m, want)
	m = rawUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyF1})
	assertKeysShownOverReview(t, m, "Review")
	assertKeysReviewState(t, m, want)
	m = rawUpdate(t, m, press('?', 0, "?"))
	assertKeysClosedOverReview(t, m)
	assertKeysReviewState(t, m, want)
	assertKeysReviewPaint(t, m, want)
	keysNavigateReviewAfterClose(t, m, want)
}

func visibleKeysBodyRows(content string) int {
	lines := strings.Split(stripANSI(content), "\n")
	title, bottom := -1, -1
	for i, line := range lines {
		if title < 0 && strings.Contains(line, "Keys") {
			title = i
			continue
		}
		if title >= 0 && (strings.Contains(line, "╰") || strings.HasPrefix(strings.TrimSpace(line), "+-")) {
			bottom = i
			break
		}
	}
	if title < 0 || bottom < 0 {
		return 0
	}
	return bottom - title - 1
}

func TestKeysF1OverReviewAt40x12ShowsAtLeastFiveBodyRows(t *testing.T) {
	t.Parallel()
	m := keysReviewModel(t, 40, 12)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("setup: ctrl+o did not open Review at 40x12")
	}
	m = rawUpdate(t, m, press(tea.KeyDown, 0, ""))
	want := captureKeysReview(m)
	m = rawUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyF1})
	assertKeysShownOverReview(t, m, "Review")
	assertKeysReviewState(t, m, want)
	assertFrame(t, strings.Split(m.View().Content, "\n"), 40, 12)
	if rows := visibleKeysBodyRows(m.View().Content); rows < 5 {
		t.Fatalf("Keys over Review at 40x12 shows %d body rows, want at least 5:\n%s", rows, stripANSI(m.View().Content))
	}
	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	assertKeysClosedOverReview(t, m)
	assertKeysReviewState(t, m, want)
	assertKeysReviewPaint(t, m, want)
}
