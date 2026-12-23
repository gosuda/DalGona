package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	model "github.com/gosuda/dalgona/llm"
)

const turnSpendMicros int64 = 100_000

func newSpendHarness(t *testing.T) *harness {
	t.Helper()
	return newHarness(t, func(h *harness) {
		h.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {Price: &model.Price{InputMicros: 5_000_000_000}}}
	})
}

func mustFork(t *testing.T, source *Thread) *Thread {
	t.Helper()
	fork, err := source.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	return fork
}

func mustRevert(t *testing.T, thread *Thread, beforeTurn string) {
	t.Helper()
	if err := thread.Revert(t.Context(), beforeTurn); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) requireSpend(cache *SpendCache, thread *Thread, own, total int64) {
	h.t.Helper()
	ledger, err := AggregateJournalSpend(h.journal, cache, h.cfg.Config, thread.ID())
	if err != nil {
		h.t.Fatal(err)
	}
	if ledger.ThreadMicros != own || ledger.TotalMicros != total {
		h.t.Fatalf("thread %s spend = %d of total %d, want %d of %d", thread.ID(), ledger.ThreadMicros, ledger.TotalMicros, own, total)
	}
	if len(ledger.Models) != 1 || ledger.Models[0].CostMicros != total || ledger.ByProvider["openai"] != total {
		h.t.Fatalf("model rows %+v and providers %v, want %d micros", ledger.Models, ledger.ByProvider, total)
	}
}

func TestSpendTotalKeepsRevertedTurnThatAForkHolds(t *testing.T) {
	t.Parallel()
	h := newSpendHarness(t)
	parent, turns := h.twoTurns()
	child := mustFork(t, parent)
	cache := NewSpendCache()
	h.requireSpend(cache, parent, 2*turnSpendMicros, 2*turnSpendMicros)
	mustRevert(t, parent, turns[1])
	h.requireSpend(cache, parent, turnSpendMicros, 2*turnSpendMicros)
	_, misses := cache.Stats()
	h.requireSpend(cache, child, 2*turnSpendMicros, 2*turnSpendMicros)
	if _, warm := cache.Stats(); warm != misses {
		t.Fatalf("warm read reloaded %d threads", warm-misses)
	}
}

func TestSpendTotalCountsSharedTurnOnceAcrossForkTree(t *testing.T) {
	t.Parallel()
	h := newSpendHarness(t)
	parent, turns := h.twoTurns()
	child := mustFork(t, parent)
	sibling := mustFork(t, parent)
	grandchild := mustFork(t, child)
	cache := NewSpendCache()
	mustRevert(t, parent, turns[1])
	h.requireSpend(cache, grandchild, 2*turnSpendMicros, 2*turnSpendMicros)
	mustRevert(t, child, turns[1])
	mustRevert(t, sibling, turns[1])
	h.requireSpend(cache, child, turnSpendMicros, 2*turnSpendMicros)
	mustRevert(t, grandchild, turns[1])
	h.requireSpend(cache, grandchild, turnSpendMicros, turnSpendMicros)
	h.requireSpend(cache, parent, turnSpendMicros, turnSpendMicros)
}

func appendUnrelatedCopy(t *testing.T, h *harness, source *Thread, id string) {
	t.Helper()
	for _, rec := range h.events(source.ID()) {
		if created, ok := rec.Event.(event.SessionCreated); ok {
			created.ID, created.ForkOf = id, ""
			rec.Event = created
		}
		raw, err := event.Encode(rec.Event)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.journal.Append(t.Context(), id, raw); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSpendTotalKeepsUnrelatedLineagesApart(t *testing.T) {
	t.Parallel()
	h := newSpendHarness(t)
	parent, turns := h.twoTurns()
	child := mustFork(t, parent)
	appendUnrelatedCopy(t, h, parent, "unrelated")
	mustRevert(t, parent, turns[1])
	h.requireSpend(NewSpendCache(), child, 2*turnSpendMicros, 4*turnSpendMicros)
}

func damageThreadTail(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	path := filepath.Join(h.home, "sessions", thread.ID(), "journal.jsonl")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString("broken\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestSpendTotalKeepsDamagedForkPrefixInItsLineage(t *testing.T) {
	t.Parallel()
	h := newSpendHarness(t)
	parent, turns := h.twoTurns()
	child := mustFork(t, parent)
	mustRevert(t, parent, turns[1])
	damageThreadTail(t, h, child)
	cache := NewSpendCache()
	for range 2 {
		h.requireSpend(cache, parent, turnSpendMicros, 2*turnSpendMicros)
	}
}
