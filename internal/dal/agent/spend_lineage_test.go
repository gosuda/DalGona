package agent_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	model "github.com/gosuda/dalgona/llm"
)

type lineageTurnSpec struct {
	turnID string
	itemID string
	tokens int
}

func forkSpendConfig() config.Config {
	price := model.Price{InputMicros: 1_000_000}
	return config.Config{
		Models: map[string]config.ModelSpec{
			"openai/gpt-test": {Price: &price},
		},
	}
}

func makeLineageSession(id, forkOf string, turns []lineageTurnSpec, revertAfterSeq uint64) []event.Seqd {
	var records []event.Seqd
	seq := uint64(1)
	records = append(records, event.Seqd{
		Seq:   seq,
		Event: event.SessionCreated{ID: id, ForkOf: forkOf, Cwd: "/w", Model: "openai/gpt-test", Approval: "auto", Sandbox: "workspace-write", Runner: "local"},
	})
	for _, turn := range turns {
		seq++
		records = append(records, event.Seqd{Seq: seq, Event: event.TurnStarted{TurnID: turn.turnID}})
		seq++
		records = append(records, event.Seqd{Seq: seq, Event: event.UserMessage{ItemID: "u-" + turn.itemID, TurnID: turn.turnID, Kind: "prompt", Text: turn.turnID}})
		seq++
		records = append(records, event.Seqd{Seq: seq, Event: event.AssistantMessage{
			ItemID: turn.itemID, TurnID: turn.turnID, Text: "ok", StopReason: "stop",
			Usage: event.Usage{Input: turn.tokens},
		}})
	}
	if revertAfterSeq != 0 {
		seq++
		records = append(records, event.Seqd{Seq: seq, Event: event.Branch{ParentSeq: revertAfterSeq}})
	}
	return records
}

func mustLoadSpend(t *testing.T, cache *agent.SpendCache, id string, headSeq uint64, records []event.Seqd) *agent.CachedSessionSpend {
	t.Helper()
	got, err := cache.GetOrLoad(id, headSeq, func() ([]event.Seqd, bool, error) {
		return records, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSpendCountsActiveHistoryUnionAcrossForkLineageAfterParentRevert(t *testing.T) {
	t.Parallel()
	cfg := forkSpendConfig()
	twoTurns := []lineageTurnSpec{
		{turnID: "t-1", itemID: "a-1", tokens: 100_000},
		{turnID: "t-2", itemID: "a-2", tokens: 100_000},
	}

	parentReverted := agent.SummarizeSessionEvents(makeLineageSession("parent", "", twoTurns, 4), 0)
	childRetaining := agent.SummarizeSessionEvents(makeLineageSession("child", "parent", twoTurns, 0), 0)
	sessions := map[string]*agent.CachedSessionSpend{
		"parent": parentReverted,
		"child":  childRetaining,
	}

	parentLedger := agent.ReduceSpend(sessions, cfg, "parent")
	childLedger := agent.ReduceSpend(sessions, cfg, "child")
	if parentLedger.ThreadMicros != 100_000 || childLedger.ThreadMicros != 200_000 || parentLedger.TotalMicros != 200_000 || childLedger.TotalMicros != 200_000 {
		t.Fatalf("parent=%+v child=%+v, want parent 100000, child 200000, combined 200000", parentLedger, childLedger)
	}

	sessions["sibling"] = agent.SummarizeSessionEvents(makeLineageSession("sibling", "parent", twoTurns, 0), 0)
	sessions["grandchild"] = agent.SummarizeSessionEvents(makeLineageSession("grandchild", "child", twoTurns, 0), 0)
	extended := agent.ReduceSpend(sessions, cfg, "grandchild")
	if extended.ThreadMicros != 200_000 || extended.TotalMicros != 200_000 {
		t.Fatalf("extended lineage ledger = %+v, want 200000 thread and 200000 total", extended)
	}

	sessions["child"] = agent.SummarizeSessionEvents(makeLineageSession("child", "parent", twoTurns, 4), 0)
	sessions["sibling"] = agent.SummarizeSessionEvents(makeLineageSession("sibling", "parent", twoTurns, 4), 0)
	sessions["grandchild"] = agent.SummarizeSessionEvents(makeLineageSession("grandchild", "child", twoTurns, 4), 0)
	allReverted := agent.ReduceSpend(sessions, cfg, "child")
	if allReverted.ThreadMicros != 100_000 || allReverted.TotalMicros != 100_000 {
		t.Fatalf("all reverted ledger = %+v, want 100000", allReverted)
	}
}

func TestSpendIsolatesUnrelatedLineagesIncompletePrefixesAndWarmCache(t *testing.T) {
	t.Parallel()
	cfg := forkSpendConfig()
	twoTurns := []lineageTurnSpec{
		{turnID: "t-1", itemID: "a-1", tokens: 100_000},
		{turnID: "t-2", itemID: "a-2", tokens: 100_000},
	}
	unrelatedTurns := []lineageTurnSpec{
		{turnID: "t-1", itemID: "a-1", tokens: 150_000},
	}

	parentFull := makeLineageSession("parent", "", twoTurns, 4)
	childFull := makeLineageSession("child", "parent", twoTurns, 0)
	unrelatedFull := makeLineageSession("unrelated", "", unrelatedTurns, 0)

	cache := agent.NewSpendCache()
	parentIncomplete := mustLoadSpend(t, cache, "parent", 8, parentFull[:1])
	childCached := mustLoadSpend(t, cache, "child", 7, childFull)
	unrelatedCached := mustLoadSpend(t, cache, "unrelated", 4, unrelatedFull)

	partialLedger := agent.ReduceSpend(map[string]*agent.CachedSessionSpend{
		"parent":    parentIncomplete,
		"child":     childCached,
		"unrelated": unrelatedCached,
	}, cfg, "child")
	if partialLedger.ByThread["parent"] != 0 || partialLedger.ThreadMicros != 200_000 || partialLedger.TotalMicros != 350_000 {
		t.Fatalf("partial prefix ledger = %+v, want parent=0 child=200000 total=350000", partialLedger)
	}

	parentWarm := mustLoadSpend(t, cache, "parent", 8, parentFull)
	childWarm, err := cache.GetOrLoad("child", 7, func() ([]event.Seqd, bool, error) {
		t.Fatal("expected warm cache hit for child")
		return nil, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertWarmLineageLedger(t, cache, cfg, map[string]*agent.CachedSessionSpend{
		"parent":    parentWarm,
		"child":     childWarm,
		"unrelated": unrelatedCached,
	})
}

func assertWarmLineageLedger(
	t *testing.T,
	cache *agent.SpendCache,
	cfg config.Config,
	sessions map[string]*agent.CachedSessionSpend,
) {
	t.Helper()
	warmLedger := agent.ReduceSpend(sessions, cfg, "parent")
	hits, misses := cache.Stats()
	if warmLedger.ThreadMicros != 100_000 || warmLedger.ByThread["child"] != 200_000 || warmLedger.TotalMicros != 350_000 {
		t.Fatalf("warm ledger=%+v", warmLedger)
	}
	if hits != 1 || misses != 4 {
		t.Fatalf("hits=%d misses=%d, want 1 and 4", hits, misses)
	}
}
