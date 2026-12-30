//go:build gui

package transcript

import (
	"context"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const copyingSelection = "Copying the selection."

type pendingSelectionCopy struct {
	pane   *pane
	cancel context.CancelFunc
	done   <-chan sourceCopyResult
}

func (t *Transcript) writeCopy(p *pane, sel document.Selection) {
	t.cancelSelectionCopy()
	pager := t.pagerFor(p.key)
	snapshot := p.scope.CopySnapshot()
	if _, resident := pager.(residentPager); !resident {
		for i := 0; i < snapshot.Len(); i++ {
			if doc, ok := snapshot.Loaded(i); ok && doc.Format() == document.FormatReplica {
				snapshot.Unload(i)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	done := make(chan sourceCopyResult, 1)
	t.pendingSelectionCopy = &pendingSelectionCopy{pane: p, cancel: cancel, done: done}
	t.notice = copyingSelection
	wake := t.deps.Wake
	go func() {
		defer cancel()
		text, err := snapshot.Copy(ctx, sel, pager)
		if ctx.Err() == context.Canceled {
			return
		}
		if err == nil {
			err = ctx.Err()
		}
		done <- sourceCopyResult{text: text, err: err}
		if wake != nil {
			wake()
		}
	}()
}

func (t *Transcript) cancelSelectionCopy() {
	if pending := t.pendingSelectionCopy; pending != nil {
		t.pendingSelectionCopy = nil
		pending.cancel()
		if t.notice == copyingSelection {
			t.notice = ""
		}
	}
}

func (t *Transcript) finishSelectionCopy(gtx layout.Context) {
	pending := t.pendingSelectionCopy
	if pending == nil {
		return
	}
	select {
	case result := <-pending.done:
		t.cancelSelectionCopy()
		if result.err != nil {
			t.notice = messages.ReaderCopyFailed(result.err.Error())
			return
		}
		if err := platform.WriteText(gtx.Source, result.text); err != nil {
			t.notice = messages.ReaderCopyFailed(err.Error())
			return
		}
		t.notice = "Copied the selection."
	default:
	}
}
