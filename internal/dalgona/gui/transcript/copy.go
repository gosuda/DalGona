//go:build gui

package transcript

import "github.com/gosuda/dalgona/internal/dalgona/gui/document"

func selectionText(doc *document.Document, span spillBounds) (string, error) {
	if doc.Len() == 0 {
		return "", nil
	}
	from, to := span.from, span.to
	if !span.partialEnd {
		if end, err := doc.End(); err == nil {
			to = end
		} else {
			to.Offset = len(doc.Source())
		}
	}
	return doc.Text(from, to)
}
