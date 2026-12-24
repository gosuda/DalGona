package agent

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/document"
	model "github.com/gosuda/dalgona/llm"
	"github.com/gosuda/marksani"
)

type gatedDocumentProvider struct {
	release chan struct{}
	once    sync.Once
}

func (p *gatedDocumentProvider) releaseStream() {
	p.once.Do(func() { close(p.release) })
}

func (p *gatedDocumentProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test"}}, nil
}

func (p *gatedDocumentProvider) Stream(ctx context.Context, _ model.Request) (model.Stream, error) {
	stream := model.NewEventStream(ctx, 8)
	go func() {
		defer stream.Finish(nil)
		stream.Emit(model.TextDelta{Text: "# Heading\n\npartial *open"})
		select {
		case <-p.release:
		case <-ctx.Done():
			return
		}
		stream.Emit(model.TextDelta{Text: " tail*\n"})
		stream.Emit(model.Done{StopReason: "stop"})
	}()
	return stream, nil
}

func TestAgentTurnFeedsAndFinishesSharedDocument(t *testing.T) {
	provider := &gatedDocumentProvider{release: make(chan struct{})}
	defer provider.releaseStream()
	h := newHarness(t, func(h *harness) {
		h.cfg.Providers = func(RetryFunc) (*model.Registry, error) {
			registry := model.NewRegistry()
			return registry, registry.Register("openai", provider)
		}
	})
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	h.submit(thread, "stream a document")
	itemID := waitForDocumentDelta(t, updates)
	key := document.MessageKey{Thread: thread.ID(), Item: itemID}
	docs := h.host.Documents()
	if docs == nil {
		t.Fatal("host has no document service")
	}
	patches := make(chan marksani.Patch, 32)
	snapshot, stop := attachDocumentChannel(t, docs, key, patches)
	defer stop()
	assertDocumentIdentity(t, snapshot, itemID)
	previewDocument(t, docs, key)
	assertLiveDocumentSource(t, docs, key, []byte("# Heading\n\npartial *open"))
	provider.releaseStream()
	h.waitIdle(thread)
	if !collectFinalDocumentPatch(t, itemID, patches) {
		t.Fatal("no final document patch delivered")
	}
	if _, err := docs.Snapshot(key); !errors.Is(err, document.ErrNoSession) {
		t.Fatalf("snapshot after turn error = %v", err)
	}
}

func waitForDocumentDelta(t *testing.T, updates <-chan Update) string {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case update := <-updates:
			if update.Kind == UpdateTextDelta {
				return update.ItemID
			}
		case <-deadline:
			t.Fatal("timed out waiting for live text delta")
			return ""
		}
	}
}

func attachDocumentChannel(t *testing.T, docs *document.Service, key document.MessageKey, patches chan<- marksani.Patch) (document.Snapshot, func()) {
	t.Helper()
	snapshot, stop, err := docs.Attach(key, func(patch marksani.Patch) error {
		patches <- patch
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot, stop
}

func assertDocumentIdentity(t *testing.T, snapshot document.Snapshot, itemID string) {
	t.Helper()
	if snapshot.Generation != itemID || snapshot.DialectRevision != marksani.DialectRevision {
		t.Fatalf("snapshot identity generation=%q dialect=%d", snapshot.Generation, snapshot.DialectRevision)
	}
}

func previewDocument(t *testing.T, docs *document.Service, key document.MessageKey) {
	t.Helper()
	if err := docs.Preview(key); err != nil {
		t.Fatal(err)
	}
}

func assertLiveDocumentSource(t *testing.T, docs *document.Service, key document.MessageKey, first []byte) {
	t.Helper()
	snapshot, err := docs.Snapshot(key)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Through != len(first) {
		t.Fatalf("snapshot Through = %d, want %d", snapshot.Through, len(first))
	}
	preview, err := docs.CopySource(key, marksani.Span{Start: 0, End: len(first)})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(preview, first) {
		t.Fatalf("CopySource = %q, want %q", preview, first)
	}
}

func collectFinalDocumentPatch(t *testing.T, itemID string, patches <-chan marksani.Patch) bool {
	t.Helper()
	final := false
	for {
		select {
		case patch := <-patches:
			if patch.Generation != itemID {
				t.Fatalf("patch generation = %q, want %q", patch.Generation, itemID)
			}
			final = final || patch.Final
		default:
			return final
		}
	}
}
