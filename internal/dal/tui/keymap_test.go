package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type keyChord struct {
	wire  string
	id    keyAction
	label string
	msg   tea.KeyPressMsg
}

var defaultChords = []keyChord{
	{"cycle_mode", keyCycleMode, "Shift+Tab", press(tea.KeyTab, tea.ModShift, "")},
	{"queue_followup", keyQueueFollowup, "Alt+Enter", press(tea.KeyEnter, tea.ModAlt, "")},
	{"review", keyReview, "Ctrl+O", press('o', tea.ModCtrl, "")},
	{"history", keyHistory, "Ctrl+R", press('r', tea.ModCtrl, "")},
	{"editor", keyEditor, "Ctrl+G", press('g', tea.ModCtrl, "")},
	{"recall_queued", keyRecallQueued, "Alt+Up", press(tea.KeyUp, tea.ModAlt, "")},
	{"machines", keyMachines, "Ctrl+G", press('g', tea.ModCtrl, "")},
}

var reviewChords = buildReviewChords()

func buildReviewChords() []keyChord {
	chords := []keyChord{
		{label: "Ctrl+Up", msg: press(tea.KeyUp, tea.ModCtrl, "")},
		{label: "Ctrl+Down", msg: press(tea.KeyDown, tea.ModCtrl, "")},
		{label: "Ctrl+Left", msg: press(tea.KeyLeft, tea.ModCtrl, "")},
		{label: "Ctrl+Right", msg: press(tea.KeyRight, tea.ModCtrl, "")},
		{label: "Alt+Down", msg: press(tea.KeyDown, tea.ModAlt, "")},
		{label: "Alt+Tab", msg: press(tea.KeyTab, tea.ModAlt, "")},
	}
	fLabels := []string{"F2", "F3", "F4", "F5", "F7", "F8", "F9", "F10", "F11", "F12"}
	fCodes := []rune{tea.KeyF2, tea.KeyF3, tea.KeyF4, tea.KeyF5, tea.KeyF7, tea.KeyF8, tea.KeyF9, tea.KeyF10, tea.KeyF11, tea.KeyF12}
	for i, code := range fCodes {
		chords = append(chords, keyChord{label: fLabels[i], msg: press(code, 0, "")})
	}
	for _, r := range "BDFLOQSXY" {
		chords = append(chords, keyChord{label: "Ctrl+" + string(r), msg: press(r-'A'+'a', tea.ModCtrl, "")})
	}
	for r := 'A'; r <= 'Z'; r++ {
		if r == 'B' || r == 'Q' {
			continue
		}
		chords = append(chords, keyChord{label: "Alt+" + string(r), msg: press(r-'A'+'a', tea.ModAlt, "")})
	}
	return chords
}

func mustResolve(t *testing.T, raw map[string]string) keymap {
	t.Helper()
	keys, err := resolveKeys(raw)
	if err != nil {
		t.Fatalf("resolveKeys(%v): %v", raw, err)
	}
	return keys
}

func checkKeysError(t *testing.T, err error, want string) string {
	t.Helper()
	binding, ok := errors.AsType[*keyBindingError](err)
	if !ok {
		t.Fatalf("unexpected binding error: %v", err)
	}
	msg := binding.MaskedDiagnostic(func(text string) string { return text })
	if !strings.Contains(msg, "[keys]") {
		t.Fatalf("error = %q, want [keys] context", msg)
	}
	if want != "" && !strings.Contains(msg, want) {
		t.Fatalf("error = %q, want offending action %q named", msg, want)
	}
	if strings.ContainsRune(msg, 0x1b) || strings.ContainsRune(msg, 0) {
		t.Fatalf("error = %q, want no raw escape or NUL bytes", msg)
	}
	return msg
}

func mustReject(t *testing.T, raw map[string]string, want string) string {
	t.Helper()
	_, err := resolveKeys(raw)
	if err == nil {
		t.Fatalf("resolveKeys(%v) succeeded, want error naming %q", raw, want)
	}
	return checkKeysError(t, err, want)
}

func assertBinding(t *testing.T, keys keymap, id keyAction, label string, msg tea.KeyPressMsg) {
	t.Helper()
	if got := keys.label(id); got != label {
		t.Fatalf("label(%s) = %q, want %q", id, got, label)
	}
	if !keys.match(id, msg) {
		t.Fatalf("bound %s = %q did not match its physical press %v", id, label, msg)
	}
}

func checkDefaultChords(t *testing.T, source string, keys keymap) {
	t.Helper()
	for _, want := range defaultChords {
		if got := keys.label(want.id); got != want.label {
			t.Errorf("%s: label(%s) = %q, want default %q", source, want.wire, got, want.label)
		}
		for _, other := range defaultChords {
			if got := keys.match(other.id, want.msg); got != (other.msg == want.msg) {
				t.Errorf("%s: match(%s, physical %s) = %t, want %t", source, other.wire, want.label, got, other.msg == want.msg)
			}
		}
	}
}

func TestKeymapDefaultsFromNilEmptyAndZero(t *testing.T) {
	t.Parallel()
	variants := []struct {
		name string
		keys keymap
	}{
		{"nil", mustResolve(t, nil)},
		{"empty", mustResolve(t, map[string]string{})},
		{"zero", keymap{}},
	}
	for _, variant := range variants {
		checkDefaultChords(t, variant.name, variant.keys)
	}
	f2 := press(tea.KeyF2, 0, "")
	for _, want := range defaultChords {
		keys := mustResolve(t, map[string]string{want.wire: "F2"})
		assertBinding(t, keys, want.id, "F2", f2)
		if keys.match(want.id, want.msg) {
			t.Fatalf("wire %q bound to F2 still matched its old default %s", want.wire, want.label)
		}
	}
}

func recordPrimaryRow(t *testing.T, row keyHelp, want, seen map[string]string) {
	t.Helper()
	id := string(row.id)
	label, ok := want[id]
	if !ok {
		t.Fatalf("keyTable primary row for unexpected id %q", row.id)
	}
	if _, dup := seen[id]; dup {
		t.Fatalf("keyTable has two primary rows for %q", id)
	}
	if row.keys != label {
		t.Errorf("keyTable primary row for %q keys = %q, want default %q", id, row.keys, label)
	}
	seen[id] = row.keys
}

func TestKeymapKeyTableIDsMatchSevenActions(t *testing.T) {
	t.Parallel()
	want := map[string]string{}
	for _, chord := range defaultChords {
		want[string(chord.id)] = chord.label
	}
	seen := map[string]string{}
	for _, row := range keyTable {
		if row.id == "" || row.keys == "" {
			continue
		}
		recordPrimaryRow(t, row, want, seen)
	}
	for _, chord := range defaultChords {
		if _, ok := seen[string(chord.id)]; !ok {
			t.Errorf("keyTable has no primary row for %q", chord.id)
		}
	}
}

func TestKeymapValidSpellingsRoundTrip(t *testing.T) {
	t.Parallel()
	for _, tc := range reviewChords {
		keys := mustResolve(t, map[string]string{"review": tc.label})
		assertBinding(t, keys, keyReview, tc.label, tc.msg)
	}
}

func TestKeymapRejectsMalformedAndUnsupportedSpellings(t *testing.T) {
	t.Parallel()
	chords := []string{
		"", " ", "Ctrl+", "Alt+", "Ctrl", "+", "ctrl+o", "Ctrl+o", "CTRL+O", "Alt+k", "f2",
		"F13", "F0", "F01", "o", "?", "/", "Shift+Enter", "Shift+O", "Ctrl+Shift+O",
		"Alt+Shift+Up", "Ctrl+Alt+O", "Meta+O", "Ctrl+1", "Ctrl+/", "Ctrl+é", "Ctrl+OO",
		"Ctrl+O ", " Ctrl+O", "Ctrl+O+Enter", "Ctrl++O", "F2 F3", "enter", "shift+tab",
	}
	for _, chord := range chords {
		mustReject(t, map[string]string{"review": chord}, "review")
	}
}

func TestKeymapRejectsFixedReservations(t *testing.T) {
	t.Parallel()
	for _, r := range "ACEHIJKMNPTUVWZ" {
		mustReject(t, map[string]string{"review": "Ctrl+" + string(r)}, "review")
	}
	chords := []string{
		"Alt+B", "Alt+Q", "Alt+Left", "Alt+Right", "Ctrl+Enter", "Ctrl+Tab", "F1", "F6",
		"Enter", "Up", "Down", "Left", "Right", "Tab",
		"Ctrl+-", "Ctrl+_", "Ctrl+Shift+-", "Ctrl+^", "Ctrl+Shift+6",
	}
	for _, chord := range chords {
		mustReject(t, map[string]string{"review": chord}, "review")
	}
}

func TestKeymapRejectsUnknownIDsAndScopeShadowing(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"bogus", "Review", "ctrl_o", "queue", "review ", "cycles"} {
		mustReject(t, map[string]string{id: "F2"}, id)
	}
	mustReject(t, map[string]string{"": "F2"}, "")
	for _, id := range []string{"review", "machines"} {
		for _, chord := range []string{"Shift+Tab", "Alt+Enter"} {
			mustReject(t, map[string]string{
				"cycle_mode":     "F2",
				"queue_followup": "F3",
				id:               chord,
			}, id)
		}
	}
}

func TestKeymapErrorsQuoteUntrustedInputSafely(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  map[string]string
		want string
	}{
		{map[string]string{"review": "Ctrl+O\x1b[31m"}, "review"},
		{map[string]string{"review": "\x07Ctrl+O"}, "review"},
		{map[string]string{"rev\x1biew": "F2"}, "rev"},
	}
	for _, tc := range cases {
		msg := mustReject(t, tc.raw, tc.want)
		for _, r := range msg {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("error leaked raw control %U: %q", r, msg)
			}
		}
	}
}

func TestKeymapDuplicateEffectiveBindings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  map[string]string
		want string
	}{
		{map[string]string{"review": "Ctrl+R"}, "review"},
		{map[string]string{"machines": "Ctrl+O"}, "machines"},
		{map[string]string{"editor": "Ctrl+O"}, "editor"},
		{map[string]string{"review": "Ctrl+G"}, "review"},
		{map[string]string{"cycle_mode": "Alt+Up"}, "cycle_mode"},
		{map[string]string{"queue_followup": "Ctrl+R"}, "queue_followup"},
		{map[string]string{"history": "Alt+Enter"}, "history"},
		{map[string]string{"review": "F2", "history": "F2"}, ""},
		{map[string]string{"review": "F2", "machines": "F2"}, ""},
	}
	for _, tc := range cases {
		mustReject(t, tc.raw, tc.want)
	}
}

func TestKeymapOverriddenAwayDefaultsCanBeReused(t *testing.T) {
	t.Parallel()
	ctrlO := press('o', tea.ModCtrl, "")
	keys := mustResolve(t, map[string]string{"review": "F2", "history": "Ctrl+O"})
	assertBinding(t, keys, keyHistory, "Ctrl+O", ctrlO)
	assertBinding(t, keys, keyReview, "F2", press(tea.KeyF2, 0, ""))
	if keys.match(keyReview, ctrlO) {
		t.Fatal("review moved to F2 still matched Ctrl+O")
	}

	altUp := press(tea.KeyUp, tea.ModAlt, "")
	shiftTab := press(tea.KeyTab, tea.ModShift, "")
	keys = mustResolve(t, map[string]string{"cycle_mode": "Alt+Up", "recall_queued": "Shift+Tab"})
	assertBinding(t, keys, keyCycleMode, "Alt+Up", altUp)
	assertBinding(t, keys, keyRecallQueued, "Shift+Tab", shiftTab)
	if keys.match(keyCycleMode, shiftTab) {
		t.Fatal("cycle_mode after swap still matched Shift+Tab")
	}
	if keys.match(keyRecallQueued, altUp) {
		t.Fatal("recall_queued after swap still matched Alt+Up")
	}
}

func TestKeymapEditorAndMachinesShareOnlyDisjointChord(t *testing.T) {
	t.Parallel()
	f2 := press(tea.KeyF2, 0, "")
	keys := mustResolve(t, map[string]string{"editor": "F2", "machines": "F2"})
	assertBinding(t, keys, keyEditor, "F2", f2)
	assertBinding(t, keys, keyMachines, "F2", f2)

	keys = mustResolve(t, map[string]string{"editor": "F9", "machines": "F8"})
	assertBinding(t, keys, keyEditor, "F9", press(tea.KeyF9, 0, ""))
	assertBinding(t, keys, keyMachines, "F8", press(tea.KeyF8, 0, ""))
}

func TestKeymapMatcherRejectsTextAndInexactChords(t *testing.T) {
	t.Parallel()
	keys := mustResolve(t, nil)
	probes := []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{"plain letter o", press('o', 0, "o")},
		{"typed ctrl-o text", press(0, 0, "Ctrl+O")},
		{"ime text o", press(tea.KeyExtended, 0, "o")},
		{"ime committed ctrl-o text", press('o', tea.ModCtrl, "한글")},
		{"multi rune f2 text", press('f', 0, "f2")},
		{"ctrl shift o", press('o', tea.ModCtrl|tea.ModShift, "")},
		{"ctrl alt o", press('o', tea.ModCtrl|tea.ModAlt, "")},
		{"alt o", press('o', tea.ModAlt, "")},
		{"plain tab", press(tea.KeyTab, 0, "")},
		{"plain enter", press(tea.KeyEnter, 0, "")},
		{"plain up", press(tea.KeyUp, 0, "")},
		{"alt down", press(tea.KeyDown, tea.ModAlt, "")},
		{"shift alt up", press(tea.KeyUp, tea.ModAlt|tea.ModShift, "")},
		{"enter with shift alt", press(tea.KeyEnter, tea.ModAlt|tea.ModShift, "")},
		{"tab with shift ctrl", press(tea.KeyTab, tea.ModCtrl|tea.ModShift, "")},
	}
	for _, probe := range probes {
		for _, want := range defaultChords {
			if keys.match(want.id, probe.msg) {
				t.Errorf("%s matched %s from text or inexact chord %v", want.wire, probe.name, probe.msg)
			}
		}
	}

	keys = mustResolve(t, map[string]string{"review": "F2"})
	textProbes := []tea.KeyPressMsg{
		press(0, 0, "F2"),
		press('f', 0, "f2"),
		press(tea.KeyExtended, 0, "F2"),
		press(tea.KeyF2, 0, "한글"),
		press(tea.KeyF2, tea.ModShift, ""),
		press(tea.KeyF2, tea.ModCtrl, ""),
	}
	for _, probe := range textProbes {
		if keys.match(keyReview, probe) {
			t.Errorf("review bound to F2 matched text or inexact press %v", probe)
		}
	}
	if !keys.match(keyReview, press(tea.KeyF2, 0, "")) {
		t.Fatal("review bound to F2 did not match a bare physical F2 press")
	}
}

func reviewChordMsg(label string) (tea.KeyPressMsg, bool) {
	for _, chord := range reviewChords {
		if chord.label == label {
			return chord.msg, true
		}
	}
	return tea.KeyPressMsg{}, false
}

func assertAcceptedReview(t *testing.T, input string, keys keymap) {
	t.Helper()
	label := keys.label(keyReview)
	msg, ok := reviewChordMsg(label)
	if !ok {
		t.Fatalf("resolveKeys review=%q accepted with label %q outside the independent corpus", input, label)
	}
	if label != input {
		t.Fatalf("resolveKeys review=%q canonicalized to %q, want exact spelling only", input, label)
	}
	if !keys.match(keyReview, msg) {
		t.Fatalf("resolveKeys review=%q accepted but does not match physical press %v", input, msg)
	}
}

func assertNoControlLeak(t *testing.T, input, msg string) {
	t.Helper()
	for _, r := range input {
		if (r < 0x20 || r == 0x7f) && strings.ContainsRune(msg, r) {
			t.Fatalf("error for %q leaked raw control %U: %q", input, r, msg)
		}
	}
}

func FuzzKeymapResolveReview(f *testing.F) {
	seeds := []string{
		"F2", "F5", "F12", "Ctrl+O", "Ctrl+X", "Alt+K", "Alt+Down", "", "f2", "ctrl+o",
		"Ctrl+C", "F1", "F6", "Shift+Tab", "Alt+Enter", "Ctrl+O\x1b[31m", "F13", "bogus",
		"Ctrl+R", "Ctrl+G", "Alt+Up", "Alt+B", "Ctrl+Tab",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		keys, err := resolveKeys(map[string]string{"review": s})
		if err == nil {
			assertAcceptedReview(t, s, keys)
			return
		}
		msg := checkKeysError(t, err, "review")
		assertNoControlLeak(t, s, msg)
	})
}
