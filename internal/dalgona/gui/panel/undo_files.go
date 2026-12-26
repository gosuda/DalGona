//go:build gui

package panel

import (
	"fmt"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type undoFilesPanel struct {
	thread     state.ThreadKey
	preview    pending
	apply      pending
	loaded     bool
	restored   bool
	data       rpc.UndoFilesResult
	readErr    string
	applyErr   string
	restoreBtn form.Control
	retryBtn   form.Control
}

func (u *undoFilesPanel) open(r shell.Route) {
	*u = undoFilesPanel{thread: r.Thread}
}

func (u *undoFilesPanel) release(out *[]state.Intent) {
	u.preview.release(out)
	u.apply.release(out)
}

func (u *undoFilesPanel) canRestore() bool {
	return u.loaded && len(u.data.Files) > 0 && u.data.TurnID != "" && !u.restored
}

func (u *undoFilesPanel) loadPreview(s *scene) {
	u.readErr = ""
	u.applyErr = ""
	u.loaded = false
	u.restored = false
	u.preview.startCall(s, func(id state.CallID) state.Call {
		return state.UndoFilesCall(id, u.thread.Endpoint, rpc.UndoFilesParams{ThreadID: u.thread.Thread, DryRun: true})
	})
}

func (u *undoFilesPanel) settle(s *scene) {
	if v, done := u.preview.settle(s); done {
		res, err := decodeCall[rpc.UndoFilesResult](v)
		if err != nil {
			u.readErr = err.Error()
		} else {
			u.loaded, u.data = true, res
		}
	}
	if v, done := u.apply.settle(s); done {
		res, err := decodeCall[rpc.UndoFilesResult](v)
		if err != nil {
			u.applyErr = err.Error()
			s.announce(platform.AnnounceFailure, u.applyErr)
			return
		}
		u.data, u.restored, u.applyErr = res, true, ""
		s.env.Submit(state.Refresh{Thread: u.thread})
		s.announce(platform.AnnounceCompletion, messages.PanelFilesRestored(len(res.Files)))
	}
}

func (u *undoFilesPanel) handleClicks(gtx layout.Context, s *scene) {
	if u.retryBtn.Clicked(gtx) {
		u.loadPreview(s)
	}
	if u.restoreBtn.Clicked(gtx) && u.canRestore() && !u.apply.running() {
		u.applyErr = ""
		turnID := u.data.TurnID
		u.apply.startCall(s, func(id state.CallID) state.Call {
			return state.UndoFilesCall(id, u.thread.Endpoint, rpc.UndoFilesParams{
				ThreadID: u.thread.Thread,
				DryRun:   false,
				TurnID:   turnID,
			})
		})
	}
}

func (u *undoFilesPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if u.thread.Thread == "" {
		return noThread(gtx, s, "undo-files")
	}
	if !u.loaded && u.readErr == "" && !u.preview.running() {
		u.loadPreview(s)
	}
	u.settle(s)
	u.handleClicks(gtx, s)
	content := u.body(s)
	if u.applyErr != "" {
		content = append(content,
			s.alert(messages.PanelRestoreFailed(u.applyErr)),
			func(gtx layout.Context) layout.Dimensions {
				return u.retryBtn.Button(gtx, s.frame.Focusable, s.env, "Refresh preview", chrome.ButtonSecondary)
			},
		)
	}
	u.restoreBtn.Disabled = !u.canRestore()
	u.restoreBtn.Busy = ""
	if u.apply.running() {
		u.restoreBtn.Busy = "Restoring"
	}
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return u.restoreBtn.Button(gtx, s.frame.Focusable, s.env, "Restore files", chrome.ButtonDestructive)
	}}
	n, row := rows(content)
	return s.show(gtx, Content{
		Title:   titles["undo-files"],
		Context: ThreadContext(s.env.View, u.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
	})
}

func (u *undoFilesPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.note("Restores workspace files from pre-turn snapshots. Thread history stays intact; use /revert to rewind turns."),
	}
	if u.readErr != "" {
		return append(out,
			s.alert(messages.PanelUndoPreviewFailed(u.readErr)),
			func(gtx layout.Context) layout.Dimensions {
				return u.retryBtn.Button(gtx, s.frame.Focusable, s.env, "Try again", chrome.ButtonSecondary)
			},
		)
	}
	if !u.loaded {
		return append(out, s.note("Checking restorable files…"))
	}
	if len(u.data.Files) == 0 {
		return append(out, s.para("No restorable file snapshots are available for the latest turn."))
	}
	heading := messages.PanelRestorePreview(u.data.TurnID, len(u.data.Files))
	if u.restored {
		heading = messages.PanelTurnRestored(u.data.TurnID, len(u.data.Files))
	}
	out = append(out, s.legend(heading))
	for _, f := range u.data.Files {
		out = append(out, s.code(formatUndoEntryRow(f)))
	}
	return out
}

func formatUndoEntryRow(f rpc.UndoFileEntry) string {
	row := fmt.Sprintf("%s · %s", f.Path, shortSHA(f.RestoredSHA))
	if f.ModeFallback {
		return row + " · mode 0644 (original mode missing)"
	}
	if f.RestoredMode != "" {
		return row + " · mode " + f.RestoredMode
	}
	return row
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
