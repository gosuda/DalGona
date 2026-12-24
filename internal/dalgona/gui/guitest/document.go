//go:build gui

package guitest

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (p *Fixture) documentReply(method string, raw jsontext.Value) (any, error) {
	switch method {
	case rpc.MethodDocumentSnapshot:
		var in rpc.DocumentSnapshotParams
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		return p.documentSnapshot(in)
	case rpc.MethodDocumentSource:
		var in rpc.DocumentSourceParams
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		return p.documentSource(in)
	}
	return nil, rpc.NativeKind(rpc.ErrorNotFound)
}

func (p *Fixture) documentSnapshot(in rpc.DocumentSnapshotParams) (any, error) {
	text, ok := p.documentText(in.ItemID)
	if !ok {
		return nil, rpc.NativeKind(rpc.ErrorNotFound)
	}
	var sealed []marksani.Block
	var last marksani.Patch
	sink := func(patch marksani.Patch) error {
		sealed = append(sealed, patch.Sealed...)
		last = patch
		return nil
	}
	stream := marksani.NewStream(in.ItemID, bytes.NewReader(text), sink, marksani.Options{Images: true, D2: true, Mermaid: true})
	if err := stream.Feed(text); err != nil {
		return nil, err
	}
	if err := stream.Finish(); err != nil {
		return nil, err
	}
	patch, err := rpc.DocumentPatchFromMarksani(in.ThreadID, in.ItemID, marksani.Patch{
		Generation: in.ItemID, Base: last.Base, Revision: last.Revision, Through: last.Through, Final: last.Final, Sealed: sealed, Tail: last.Tail,
	})
	if err != nil {
		return nil, err
	}
	if patch.Sealed == nil {
		patch.Sealed = []rpc.DocumentBlock{}
	}
	if patch.Tail == nil {
		patch.Tail = []rpc.DocumentBlock{}
	}
	return rpc.DocumentSnapshot{
		SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: in.ThreadID, ItemID: in.ItemID,
		Generation: in.ItemID, DialectRevision: marksani.DialectRevision,
		Revision: patch.Revision, Through: patch.Through, Final: patch.Final,
		Sealed: patch.Sealed, Tail: patch.Tail,
	}, nil
}

func (p *Fixture) documentSource(in rpc.DocumentSourceParams) (any, error) {
	text, ok := p.documentText(in.ItemID)
	if !ok {
		return nil, rpc.NativeKind(rpc.ErrorNotFound)
	}
	if in.Generation != in.ItemID || in.DialectRevision != marksani.DialectRevision {
		return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
	}
	start, end := in.Span.Start, in.Span.End
	if start < 0 || end > len(text) || start > end {
		return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	return rpc.DocumentSourceResult{
		ThreadID: in.ThreadID, ItemID: in.ItemID, Generation: in.ItemID,
		DialectRevision: marksani.DialectRevision,
		Span:            rpc.DocumentSpan{Start: start, End: end},
		Source:          slices.Clone(text[start:end]),
	}, nil
}

func (p *Fixture) documentText(itemID string) ([]byte, bool) {
	for _, turn := range p.Turns {
		for _, item := range turn.Items {
			if item.ID != itemID {
				continue
			}
			for _, content := range item.Contents {
				if data, ok := p.Contents[content.ContentID]; ok && len(data) > 0 {
					return data, true
				}
			}
			return nil, false
		}
	}
	return nil, false
}
