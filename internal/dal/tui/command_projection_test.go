package tui

import "testing"

func TestCommandSubjectExposesOverrideWithoutChangingClipboard(t *testing.T) {
	t.Parallel()
	const command = "printf 'safe\u202eabc'"
	turns := copyTurns()
	item := &turns[0].Items[2]
	item.Command, item.Target = command, command
	m := copyModel(t, &treeCaller{turns: turns})
	if got := m.commandRow(*item, verbosityFull).subject; got != "printf 'safe<U+202E>abc'" {
		t.Errorf("command subject = %q", got)
	}
	m, cmd := submitSlash(t, m, "/copy cmd")
	_, messages := drainCallResults(t, m, cmd)
	if got := clipboardText(t, messages); got != command {
		t.Errorf("copied command = %q", got)
	}
	item.Command, item.Target = "printf '<U+202E>'\nnext", "printf '<U+202E>'"
	if got := m.commandRow(*item, verbosityFull).subject; got != "printf '<U+003C>U+202E>'" {
		t.Errorf("literal marker on first line = %q", got)
	}
}
