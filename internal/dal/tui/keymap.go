package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type keyAction string

const (
	keyCycleMode     keyAction = "cycle_mode"
	keyQueueFollowup keyAction = "queue_followup"
	keyReview        keyAction = "review"
	keyHistory       keyAction = "history"
	keyEditor        keyAction = "editor"
	keyRecallQueued  keyAction = "recall_queued"
	keyMachines      keyAction = "machines"
)

const keyModMask = tea.ModShift | tea.ModAlt | tea.ModCtrl | tea.ModMeta | tea.ModHyper | tea.ModSuper

type keyBinding struct {
	label string
	code  rune
	mod   tea.KeyMod
}

type keymap struct {
	bindings map[keyAction]keyBinding
}

var functionKeys = [...]struct {
	label string
	code  rune
}{
	{"F1", tea.KeyF1},
	{"F2", tea.KeyF2},
	{"F3", tea.KeyF3},
	{"F4", tea.KeyF4},
	{"F5", tea.KeyF5},
	{"F6", tea.KeyF6},
	{"F7", tea.KeyF7},
	{"F8", tea.KeyF8},
	{"F9", tea.KeyF9},
	{"F10", tea.KeyF10},
	{"F11", tea.KeyF11},
	{"F12", tea.KeyF12},
}

var defaultKeyBindings = deriveDefaultKeyBindings()

func deriveDefaultKeyBindings() map[keyAction]keyBinding {
	out := make(map[keyAction]keyBinding)
	for _, row := range keyTable {
		if row.id == "" || row.keys == "" {
			continue
		}
		if _, dup := out[row.id]; dup {
			panic(fmt.Sprintf("[keys] %s: duplicate default key %q", row.id, row.keys))
		}
		b, err := resolveKeyBinding(row.id, row.keys)
		if err != nil {
			panic(fmt.Sprintf("[keys] %s: default key %q must parse and be unreserved: %v", row.id, row.keys, err))
		}
		out[row.id] = b
	}
	return out
}

func (k keymap) binding(id keyAction) keyBinding {
	if b, ok := k.bindings[id]; ok {
		return b
	}
	return defaultKeyBindings[id]
}

func (k keymap) match(id keyAction, msg tea.KeyPressMsg) bool {
	if msg.Text != "" {
		return false
	}
	b := k.binding(id)
	if b.label == "" {
		return false
	}
	return msg.Code == b.code && msg.Mod&keyModMask == b.mod
}

func (k keymap) label(id keyAction) string {
	return k.binding(id).label
}

func resolveKeys(raw map[string]string) (keymap, error) {
	if len(raw) == 0 {
		return keymap{}, nil
	}
	if err := rejectUnknownKeyActions(raw); err != nil {
		return keymap{}, err
	}
	out := keymap{bindings: make(map[keyAction]keyBinding, len(raw))}
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		action := keyAction(name)
		b, err := resolveKeyBinding(action, raw[name])
		if err != nil {
			return keymap{}, err
		}
		out.bindings[action] = b
	}
	if err := checkKeyCollisions(out, raw); err != nil {
		return keymap{}, err
	}
	return out, nil
}

type keyBindingError struct {
	action                  keyAction
	before, rejected, after string
}

func (e *keyBindingError) BindingAction() string { return string(e.action) }

func (e *keyBindingError) Error() string {
	return e.MaskedDiagnostic(func(string) string { return "<redacted>" })
}

func (e *keyBindingError) MaskedDiagnostic(mask func(string) string) string {
	if e.action != "" {
		return fmt.Sprintf("terminal keys: [keys] %s: %s%q%s", e.action, e.before, mask(e.rejected), e.after)
	}
	return fmt.Sprintf("terminal keys: [keys] %s%q%s", e.before, mask(e.rejected), e.after)
}

func rejectUnknownKeyActions(raw map[string]string) error {
	unknown := make([]string, 0, len(raw))
	for name := range raw {
		if _, ok := defaultKeyBindings[keyAction(name)]; !ok {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	return &keyBindingError{rejected: unknown[0], after: ": unknown action"}
}

func resolveKeyBinding(action keyAction, text string) (keyBinding, error) {
	b, ok := parseKeyBinding(text)
	if !ok {
		return keyBinding{}, &keyBindingError{
			action:   action,
			before:   "unsupported key ",
			rejected: text,
		}
	}
	if fixedKey(b.label) || shadowsQuestions(action, b.label) {
		return keyBinding{}, &keyBindingError{action: action, before: "key ", rejected: b.label, after: " is reserved"}
	}
	return b, nil
}

func checkKeyCollisions(out keymap, raw map[string]string) error {
	ids := slices.Sorted(maps.Keys(defaultKeyBindings))
	for i, a := range ids {
		for _, b := range ids[i+1:] {
			if err := checkKeyPair(out, raw, a, b); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkKeyPair(out keymap, raw map[string]string, a, b keyAction) error {
	if disjointKeys(a, b) {
		return nil
	}
	ab, bb := out.binding(a), out.binding(b)
	if ab.code != bb.code || ab.mod != bb.mod {
		return nil
	}
	offender, other := collisionOffender(raw, a, b)
	return &keyBindingError{
		action:   offender,
		before:   "key ",
		rejected: out.binding(offender).label,
		after:    " collides with " + string(other),
	}
}

func collisionOffender(raw map[string]string, a, b keyAction) (keyAction, keyAction) {
	_, aConfigured := raw[string(a)]
	if _, bConfigured := raw[string(b)]; aConfigured && !bConfigured {
		return a, b
	}
	return b, a
}

func disjointKeys(a, b keyAction) bool {
	return (a == keyEditor && b == keyMachines) || (a == keyMachines && b == keyEditor)
}

func shadowsQuestions(action keyAction, label string) bool {
	if action != keyReview && action != keyMachines {
		return false
	}
	return label == "Shift+Tab" || label == "Alt+Enter"
}

func fixedKey(label string) bool {
	switch label {
	case "Ctrl+A", "Ctrl+C", "Ctrl+E", "Ctrl+H", "Ctrl+I", "Ctrl+J", "Ctrl+K", "Ctrl+M", "Ctrl+N", "Ctrl+P", "Ctrl+T", "Ctrl+U", "Ctrl+V", "Ctrl+W", "Ctrl+Z":
		return true
	case "Alt+B", "Alt+Q", "Alt+Left", "Alt+Right":
		return true
	case "Ctrl+Enter", "Ctrl+Tab", "F1", "F6":
		return true
	case "Enter", "Up", "Down", "Left", "Right", "Tab":
		return true
	}
	return false
}

func parseKeyBinding(label string) (keyBinding, bool) {
	if code, ok := functionKeyCode(label); ok {
		return keyBinding{label: label, code: code}, true
	}
	if label == "Shift+Tab" {
		return keyBinding{label: label, code: tea.KeyTab, mod: tea.ModShift}, true
	}
	if suffix, ok := strings.CutPrefix(label, "Ctrl+"); ok {
		return modifiedKeyBinding(label, suffix, tea.ModCtrl)
	}
	if suffix, ok := strings.CutPrefix(label, "Alt+"); ok {
		return modifiedKeyBinding(label, suffix, tea.ModAlt)
	}
	if code, ok := namedKeyCode(label); ok {
		return keyBinding{label: label, code: code}, true
	}
	return keyBinding{}, false
}

func modifiedKeyBinding(label, suffix string, mod tea.KeyMod) (keyBinding, bool) {
	if len(suffix) == 1 && suffix[0] >= 'A' && suffix[0] <= 'Z' {
		return keyBinding{label: label, code: rune(suffix[0]-'A') + 'a', mod: mod}, true
	}
	if code, ok := namedKeyCode(suffix); ok {
		return keyBinding{label: label, code: code, mod: mod}, true
	}
	return keyBinding{}, false
}

func namedKeyCode(label string) (rune, bool) {
	switch label {
	case "Enter":
		return tea.KeyEnter, true
	case "Up":
		return tea.KeyUp, true
	case "Down":
		return tea.KeyDown, true
	case "Left":
		return tea.KeyLeft, true
	case "Right":
		return tea.KeyRight, true
	case "Tab":
		return tea.KeyTab, true
	}
	return 0, false
}

func functionKeyCode(label string) (rune, bool) {
	for _, key := range functionKeys {
		if key.label == label {
			return key.code, true
		}
	}
	return 0, false
}
