package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func TestCountsNameTheAffectedContent(t *testing.T) {
	for _, row := range []struct {
		n                            int
		paste, next, folded, omitted string
	}{
		{0, "Pasted text · 0 lines", "Find next (0 matches)", "… 0 more lines folded", "… 0 more lines"},
		{1, "Pasted text · 1 line", "Find next (1 match)", "… 1 more line folded", "… 1 more line"},
		{12, "Pasted text · 12 lines", "Find next (12 matches)", "… 12 more lines folded", "… 12 more lines"},
	} {
		got := [4]string{messages.PastedText(row.n), messages.FindNext(row.n), messages.FoldedLines(row.n), messages.MoreLines(row.n)}
		if want := [4]string{row.paste, row.next, row.folded, row.omitted}; got != want {
			t.Errorf("count %d: got %q, want %q", row.n, got, want)
		}
	}
}

func TestVisibleCounts(t *testing.T) {
	for _, row := range []struct {
		n                         int
		tools, roles, exit, slots string
		keywords, files           string
	}{
		{0, "Connected with 0 tools.", "0 roles", "exit 7, 0 lines", "0 slots", "0 keywords matched", "Restored 0 files"},
		{1, "Connected with 1 tool.", "1 role", "exit 7, 1 line", "1 slot", "1 keyword matched", "Restored 1 file"},
		{2, "Connected with 2 tools.", "2 roles", "exit 7, 2 lines", "2 slots", "2 keywords matched", "Restored 2 files"},
	} {
		got := [...]string{messages.ManageConnectedTools(row.n), messages.PanelPresetRoles(row.n), messages.ComposerShellExit(7, row.n, false), messages.PanelSlotCount(row.n), messages.PanelKeywordMatchCount(row.n), messages.PanelFilesRestored(row.n)}
		if want := [...]string{row.tools, row.roles, row.exit, row.slots, row.keywords, row.files}; got != want {
			t.Errorf("count %d: got %q, want %q", row.n, got, want)
		}
	}
}

func TestCountedOperationDetails(t *testing.T) {
	for _, row := range []struct{ got, want string }{
		{messages.ManagePullResult(1, 1, 2), "Pull finished with exit code 1: 1 changed path, 2 conflicted paths."},
		{messages.ManagePullResult(0, 0, 1), "Pull finished with exit code 0: 0 changed paths, 1 conflicted path."},
		{messages.ManageRemoveBoxes(1, "{count}"), "Remove 1 box on {count}"},
		{messages.ManageConfirmCollection(1, "local"), "Confirming removes 1 box on local and every file inside it:"},
		{messages.ManageGarbageCollected("local", 1), "Garbage collection on local removed 1 box"},
		{messages.ManageBoxesRemoved(1, "{count}"), "The daemon removed 1 box: {count}."},
		{messages.ManageSharedBox("build", 1), "Box build stays for 1 other thread."},
		{messages.ManageRestored(2, "local"), "Restored 2 threads on local."},
		{messages.ManageDeliveryUncertain(1), "1 report has an uncertain delivery; it is never sent again automatically."},
		{messages.ManageBytes(1), "1 byte"},
		{messages.ManageBytes(1<<64 - 1), "18446744073709551615 bytes"},
		{messages.ManagePendingWrites(1), "1 input write waiting for acknowledgment."},
		{messages.ManageDroppedRows(1), "1 row was dropped from the start of scrollback to fit the checkpoint."},
		{messages.ManageOutputGap(2), "Output gap: older output was no longer retained 2 times; the screen continues from a fresh checkpoint."},
		{messages.PanelBundleReady(1), "Bundle ready · 1 secret masked"},
		{messages.PanelCopied("{bytes}", 1), "Copied {bytes} (1 byte)."},
		{messages.PanelRestorePreview("{count}", 1), "Turn {count} · 1 file ready to restore"},
		{messages.PanelUndoFileLine("a.txt", "abc123", "0644", false), "a.txt · abc123 · mode 0644"},
		{messages.PanelUndoFileLine("a.txt", "abc123", "", true), "a.txt · abc123 · original permissions not recorded"},
		{messages.PanelTurnRestored("{result}", 1), "Turn {result} · Restored 1 file"},
		{messages.ComposerShellExit(-1, 1, true), "exit -1, 1 line · output truncated at 64 KiB"},
		{messages.ComposerFollowUpSummary("", 1), "1 attachment"},
		{messages.ComposerFollowUpSummary("", 4), "4 attachments"},
		{messages.ComposerFollowUpSummary("", 0), ""},
		{messages.ComposerFollowUpSummary("draft", 0), "draft"},
		{messages.ComposerFollowUpSummary("draft", 1), "draft · 1 attachment"},
		{messages.ComposerFollowUpSummary("draft", 2), "draft · 2 attachments"},
		{messages.ComposerFollowUpSummary("{count}", 2), "{count} · 2 attachments"},
		{messages.ComposerFollowUpSummary("{line} · {count} attachments", 2), "{line} · {count} attachments · 2 attachments"},
		{messages.ComposerFollowUpSummary("{line}", 1), "{line} · 1 attachment"},
		{messages.ComposerQueueLabel(1), "Queued follow-ups · 1"},
		{messages.ComposerQueueLabel(0), "Queued follow-ups · 0"},
	} {
		if row.got != row.want {
			t.Errorf("got %q, want %q", row.got, row.want)
		}
	}
}

func TestUnknownReceiptSupportIsOperationScoped(t *testing.T) {
	if got, want := messages.ManageUnknownWithoutReceipts("build-{cause}", "Disconnected."), "Outcome unknown on build-{cause}: Disconnected. This daemon does not support receipt checks for this operation; reload to see the current state before trying again."; got != want {
		t.Errorf("uncovered: got %q, want %q", got, want)
	}
	if got, want := messages.ManageUnknownOutcome("build", "Disconnected."), "Outcome unknown on build: Disconnected. Check the outcome before trying again."; got != want {
		t.Errorf("covered: got %q, want %q", got, want)
	}
}
