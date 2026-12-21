//go:build gui

package transcript

import (
	"maps"
	"slices"

	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

var foldWords = map[document.FoldKind]string{document.FoldCode: "code", document.FoldDiff: "file", document.FoldQuote: "quotation"}

type foldCache struct {
	doc    *document.Document
	folds  []document.Fold
	clicks map[document.Key]*form.Control
}

func (c *foldCache) list(doc *document.Document) []document.Fold {
	if c.doc == doc || doc == nil {
		return c.folds
	}
	c.doc, c.folds = doc, doc.Folds()
	maps.DeleteFunc(c.clicks, func(key document.Key, _ *form.Control) bool {
		return !slices.ContainsFunc(c.folds, func(f document.Fold) bool { return f.Key == key })
	})
	return c.folds
}

func (c *foldCache) click(key document.Key) *form.Control {
	if c.clicks == nil {
		c.clicks = map[document.Key]*form.Control{}
	}
	click, ok := c.clicks[key]
	if !ok {
		click = new(form.Control)
		c.clicks[key] = click
	}
	return click
}

func (r *row) foldAction(ref document.RowRef, scope *document.Scope) (rowAction, bool) {
	if ref.Row != 0 || ref.Block < 0 {
		return rowAction{}, false
	}
	var quote document.Fold
	for _, fold := range r.folds.list(r.doc) {
		if fold.Blocks.Start != ref.Block {
			continue
		}
		if fold.Kind != document.FoldQuote || scope.Folded(fold.Key) {
			return r.actionForFold(fold, scope), true
		}
		quote = fold
	}
	if quote.Kind == document.FoldQuote {
		return r.actionForFold(quote, scope), true
	}
	return rowAction{}, false
}

func (r *row) codeFolds(ref document.RowRef, scope *document.Scope) (quote, code rowAction) {
	for _, fold := range r.folds.list(r.doc) {
		if fold.Blocks.Start != ref.Block {
			continue
		}
		switch fold.Kind {
		case document.FoldDiff:
			continue
		case document.FoldQuote:
			quote = r.actionForFold(fold, scope)
			if scope.Folded(fold.Key) {
				return quote, rowAction{}
			}
		case document.FoldCode:
			code = r.actionForFold(fold, scope)
		}
	}
	return quote, code
}

func (r *row) actionForFold(fold document.Fold, scope *document.Scope) rowAction {
	hidden := 0
	if scope.Folded(fold.Key) {
		hidden = fold.Rows - 1
	}
	return rowAction{click: r.folds.click(fold.Key), name: messages.ReaderFold(foldWords[fold.Kind], hidden), act: func(f *frame) {
		f.pane.folding = append(f.pane.folding, fold)
		f.gtx.Execute(op.InvalidateCmd{})
	}}
}

func (p *pane) applyFolds() bool {
	toggled := len(p.folding) > 0
	for _, fold := range p.folding {
		p.sel.ToggleFold(p.vp, fold)
	}
	p.folding = p.folding[:0]
	return toggled
}

func carryFolds(from *document.Scope, to *document.State, v *document.Viewport, rows []*row) {
	for _, r := range rows {
		for _, f := range r.folds.list(r.doc) {
			if from.Folded(f.Key) {
				to.ToggleFold(v, f)
			}
		}
	}
}
