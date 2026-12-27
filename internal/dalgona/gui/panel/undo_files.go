//go:build gui

package panel

import (
	"cmp"
	"strings"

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
	stale      bool
	data       rpc.UndoFilesResult
	readErr    string
	applyErr   string
	restoreBtn form.Control
	retryBtn   form.Control
	refreshBtn form.Control
}

func (u *undoFilesPanel) open(r shell.Route) {
	*u = undoFilesPanel{thread: r.Thread}
}

func (u *undoFilesPanel) release(out *[]state.Intent) {
	u.preview.release(out)
	u.apply.release(out)
}

func (u *undoFilesPanel) canRestore() bool {
	return u.loaded && len(u.data.Files) > 0 && strings.TrimSpace(u.data.TurnID) != "" && !u.restored && !u.stale
}

func (u *undoFilesPanel) loadPreview(s *scene) {
	u.loaded, u.restored = false, false
	u.data = rpc.UndoFilesResult{}
	u.readErr, u.applyErr = "", ""
	u.preview.startCall(s, func(id state.CallID) state.Call {
		return state.UndoFilesCall(id, u.thread.Endpoint, rpc.UndoFilesParams{ThreadID: u.thread.Thread, DryRun: true})
	})
}

func (u *undoFilesPanel) settlePreview(gtx layout.Context, s *scene) {
	v, done := u.preview.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.UndoFilesResult](v)
	if err != nil {
		u.readErr = err.Error()
		return
	}
	u.loaded, u.stale, u.data = true, false, res
	if gtx.Focused(u.refreshBtn.Tag()) {
		s.frame.Focus(gtx, s.frame.dismiss.Tag())
	}
}

func (u *undoFilesPanel) settleApply(gtx layout.Context, s *scene) {
	v, done := u.apply.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.UndoFilesResult](v)
	if data, coded := rpc.ErrorDataOf(err); coded && data.Kind == rpc.ErrorStaleRevision {
		u.expirePreview(gtx, s)
		return
	}
	if err != nil {
		u.applyErr = err.Error()
		s.announce(platform.AnnounceFailure, u.applyErr)
		return
	}
	u.data, u.restored, u.applyErr = res, true, ""
	s.env.Submit(state.Refresh{Thread: u.thread})
	s.announce(platform.AnnounceCompletion, messages.PanelFilesRestored(len(res.Files)))
}

func (u *undoFilesPanel) expirePreview(gtx layout.Context, s *scene) {
	u.stale = true
	s.announce(platform.AnnounceFailure, messages.PanelUndoPreviewStale)
	if gtx.Focused(u.restoreBtn.Tag()) {
		s.frame.Focus(gtx, u.refreshBtn.Tag())
	}
}

func (u *undoFilesPanel) canRefresh() bool {
	return u.stale || u.applyErr != ""
}

func (u *undoFilesPanel) handleClicks(gtx layout.Context, s *scene) {
	if u.retryBtn.Clicked(gtx) && u.readErr != "" {
		u.loadPreview(s)
	}
	if u.refreshBtn.Clicked(gtx) && u.canRefresh() && !u.preview.running() {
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
	u.settlePreview(gtx, s)
	u.settleApply(gtx, s)
	u.handleClicks(gtx, s)
	content := u.body(s)
	if fault := u.restoreFault(); fault != "" {
		content = append(content, s.alert(fault))
	}
	n, row := rows(content)
	return s.show(gtx, Content{
		Title:   titles["undo-files"],
		Context: ThreadContext(s.env.View, u.thread),
		Rows:    n,
		Row:     row,
		Actions: u.actions(s),
	})
}

func (u *undoFilesPanel) restoreFault() string {
	if u.stale && u.loaded {
		return messages.PanelUndoPreviewStale
	}
	if u.applyErr != "" {
		return messages.PanelRestoreFailed(u.applyErr)
	}
	return ""
}

func (u *undoFilesPanel) actions(s *scene) []layout.Widget {
	u.restoreBtn.Disabled = !u.canRestore()
	u.restoreBtn.Busy = ""
	if u.apply.running() {
		u.restoreBtn.Busy = "Restoring"
	}
	restore := func(gtx layout.Context) layout.Dimensions {
		return u.restoreBtn.Button(gtx, s.frame.Focusable, s.env, "Restore files", chrome.ButtonDestructive)
	}
	if !u.canRefresh() {
		return []layout.Widget{restore}
	}
	u.refreshBtn.Busy = ""
	if u.preview.running() {
		u.refreshBtn.Busy = "Refreshing"
	}
	refresh := func(gtx layout.Context) layout.Dimensions {
		return u.refreshBtn.Button(gtx, s.frame.Focusable, s.env, messages.PanelRefreshPreview, chrome.ButtonSecondary)
	}
	return []layout.Widget{refresh, restore}
}

func (u *undoFilesPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.note("Restores workspace files from pre-turn snapshots. Thread history stays intact; use /revert to rewind turns."),
	}
	if u.readErr != "" {
		out = append(out, s.alert(messages.PanelUndoPreviewFailed(u.readErr)))
		if u.stale {
			return out
		}
		return append(out, func(gtx layout.Context) layout.Dimensions {
			return u.retryBtn.Button(gtx, s.frame.Focusable, s.env, "Try again", chrome.ButtonSecondary)
		})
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
	mode := cmp.Or(f.Mode, f.RestoredMode)
	return messages.PanelUndoFileRow(f.Path, shortSHA(f.RestoredSHA), mode, f.ModeFallback)
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
