package document

import (
	"strings"
	"unicode/utf8"

	"github.com/gosuda/marksani"
)

func ProjectPatch(patch marksani.Patch, source []byte) marksani.Patch {
	patch.Sealed = ProjectBlocks(patch.Sealed, source)
	patch.Tail = ProjectBlocks(patch.Tail, source)
	return patch
}

func ProjectBlocks(blocks []marksani.Block, source []byte) []marksani.Block {
	if len(blocks) == 0 || len(source) == 0 {
		return blocks
	}
	out := make([]marksani.Block, len(blocks))
	for i, block := range blocks {
		out[i] = ProjectBlock(block, source)
	}
	return out
}

func ProjectBlock(block marksani.Block, source []byte) marksani.Block {
	if len(block.Children) > 0 {
		children := make([]marksani.Block, len(block.Children))
		for i, child := range block.Children {
			children[i] = ProjectBlock(child, source)
		}
		block.Children = children
		return block
	}
	if !blockCarriesControl(block) {
		return block
	}
	raw, ok := sourceSlice(block.Span, source)
	if !ok {
		return block
	}
	return marksani.Block{
		ID: block.ID, Kind: block.Kind, Span: block.Span,
		Runs: []marksani.Run{{Kind: marksani.Text, Span: block.Span, Text: SanitizeText(DecodeControlReferences(raw))}},
	}
}

func blockCarriesControl(block marksani.Block) bool {
	for _, run := range block.Runs {
		if strings.ContainsFunc(run.Text, runeNeedsProjection) {
			return true
		}
	}
	return false
}

func runeNeedsProjection(r rune) bool {
	if r == utf8.RuneError {
		return true
	}
	_, control := ControlEscape(r)
	return control
}

func sourceSlice(span marksani.Span, source []byte) (string, bool) {
	if span.Start < 0 || span.End < span.Start || span.End > len(source) {
		return "", false
	}
	raw := strings.TrimSuffix(string(source[span.Start:span.End]), "\n")
	raw = strings.TrimSuffix(raw, "\r")
	return raw, raw != ""
}
