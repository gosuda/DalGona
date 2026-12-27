package agent

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	model "github.com/gosuda/dalgona/llm"
)

type ModelSpend struct {
	Provider     string
	Model        string
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
	CostMicros   int64
}

type SpendLedger struct {
	TotalMicros  int64
	ThreadMicros int64
	ByProvider   map[string]int64
	ByThread     map[string]int64
	Models       []ModelSpend
}

type spendModelKey struct {
	provider string
	model    string
}

type spendUsageKey struct {
	turnID string
	itemID string
}

type spendActiveUsage struct {
	model string
	key   spendUsageKey
	usage event.Usage
}

type CachedSessionSpend struct {
	headSeq uint64
	forkOf  string
	active  []spendActiveUsage
}

type SpendCache struct {
	mu       sync.Mutex
	sessions map[string]*CachedSessionSpend
	hits     atomic.Int64
	misses   atomic.Int64
}

func NewSpendCache() *SpendCache {
	return &SpendCache{sessions: make(map[string]*CachedSessionSpend)}
}

func (c *SpendCache) Stats() (hits, misses int64) {
	if c == nil {
		return 0, 0
	}
	return c.hits.Load(), c.misses.Load()
}

func (c *SpendCache) GetOrLoad(id string, headSeq uint64, load func() ([]event.Seqd, error)) (*CachedSessionSpend, error) {
	if c != nil {
		c.mu.Lock()
		cached := c.sessions[id]
		c.mu.Unlock()
		if cached != nil && cached.headSeq == headSeq {
			c.hits.Add(1)
			return cached, nil
		}
		c.misses.Add(1)
	}
	records, err := load()
	if err != nil {
		if damage, ok := errors.AsType[*journal.DamageError](err); ok && damage.LineTooLong {
			return SummarizeSessionEvents(records, headSeq), err
		}
		return nil, err
	}
	entry := SummarizeSessionEvents(records, headSeq)
	c.publish(id, headSeq, entry)
	return entry, nil
}

func (c *SpendCache) publish(id string, head uint64, entry *CachedSessionSpend) {
	if c == nil || head == 0 || entry.headSeq != head {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if current := c.sessions[id]; current == nil || current.headSeq < entry.headSeq {
		c.sessions[id] = entry
	}
}

func SummarizeSessionEvents(records []event.Seqd, headSeq uint64) *CachedSessionSpend {
	entry := &CachedSessionSpend{}
	for i, rec := range records {
		if headSeq != 0 && (rec.Seq > headSeq || rec.Seq != entry.headSeq+1) {
			records = records[:i]
			break
		}
		entry.headSeq = rec.Seq
		if created, ok := rec.Event.(event.SessionCreated); ok {
			entry.forkOf = created.ForkOf
		}
	}
	entry.active = collectActiveUsage(event.ActivePath(records))
	return entry
}

func collectActiveUsage(path []event.Seqd) []spendActiveUsage {
	currentModel := ""
	out := make([]spendActiveUsage, 0)
	for _, rec := range path {
		switch e := rec.Event.(type) {
		case event.SessionCreated:
			currentModel = e.Model
		case event.UserMessage:
			if e.Model != "" {
				currentModel = e.Model
			}
		case event.AssistantMessage:
			if e.Usage != (event.Usage{}) {
				out = append(out, spendActiveUsage{
					model: cmp.Or(e.Model, currentModel),
					key:   spendUsageKey{turnID: e.TurnID, itemID: e.ItemID},
					usage: e.Usage,
				})
			}
		}
	}
	return out
}

type spendLineages map[string]string

func joinSpendLineages(sessions map[string]*CachedSessionSpend) spendLineages {
	lineages := spendLineages{}
	for id, sess := range sessions {
		if sess == nil || sess.forkOf == "" {
			continue
		}
		if child, parent := lineages.root(id), lineages.root(sess.forkOf); child != parent {
			lineages[child] = parent
		}
	}
	return lineages
}

func (l spendLineages) root(id string) string {
	for next, ok := l[id]; ok; next, ok = l[id] {
		if above, found := l[next]; found {
			l[id] = above
		}
		id = next
	}
	return id
}

type spendMessageKey struct {
	lineage string
	usage   spendUsageKey
}

type spendAccumulator struct {
	cfg        config.Config
	lineages   spendLineages
	counted    map[spendMessageKey]struct{}
	byModel    map[spendModelKey]*ModelSpend
	byProvider map[string]int64
	byThread   map[string]int64
	total      int64
}

func ReduceSpend(sessions map[string]*CachedSessionSpend, cfg config.Config, threadID string) SpendLedger {
	acc := &spendAccumulator{
		cfg:        cfg,
		lineages:   joinSpendLineages(sessions),
		counted:    make(map[spendMessageKey]struct{}),
		byModel:    make(map[spendModelKey]*ModelSpend),
		byProvider: make(map[string]int64),
		byThread:   make(map[string]int64),
	}
	for _, id := range slices.Sorted(maps.Keys(sessions)) {
		acc.addSession(id, sessions[id])
	}
	return acc.finish(threadID)
}

func (a *spendAccumulator) addSession(id string, sess *CachedSessionSpend) {
	if sess == nil {
		return
	}
	lineage := a.lineages.root(id)
	for _, item := range sess.active {
		micros, priced := spendItemCost(a.cfg, item.model, item.usage)
		if priced {
			a.byThread[id] = addSaturatingMicros(a.byThread[id], micros)
		}
		if a.countedInLineage(lineage, item.key) {
			continue
		}
		prov, bare := splitSpendModel(item.model)
		a.addCrossThreadItem(prov, bare, item.usage, micros, priced)
	}
}

func (a *spendAccumulator) countedInLineage(lineage string, usage spendUsageKey) bool {
	if usage == (spendUsageKey{}) {
		return false
	}
	key := spendMessageKey{lineage: lineage, usage: usage}
	if _, counted := a.counted[key]; counted {
		return true
	}
	a.counted[key] = struct{}{}
	return false
}

func (a *spendAccumulator) addCrossThreadItem(prov, bare string, usage event.Usage, micros int64, priced bool) {
	key := spendModelKey{provider: prov, model: bare}
	row := a.byModel[key]
	if row == nil {
		row = &ModelSpend{Provider: prov, Model: bare}
		a.byModel[key] = row
	}
	row.InputTokens += int64(usage.Input)
	row.OutputTokens += int64(usage.Output)
	row.CachedTokens += int64(usage.CacheRead) + int64(usage.CacheWrite)
	if !priced {
		return
	}
	row.CostMicros = addSaturatingMicros(row.CostMicros, micros)
	a.total = addSaturatingMicros(a.total, micros)
	a.byProvider[prov] = addSaturatingMicros(a.byProvider[prov], micros)
}

func (a *spendAccumulator) finish(threadID string) SpendLedger {
	rows := make([]ModelSpend, 0, len(a.byModel))
	for _, row := range a.byModel {
		rows = append(rows, *row)
	}
	slices.SortFunc(rows, func(x, y ModelSpend) int {
		return cmp.Or(cmp.Compare(x.Provider, y.Provider), cmp.Compare(x.Model, y.Model))
	})
	return SpendLedger{
		TotalMicros:  a.total,
		ThreadMicros: a.byThread[threadID],
		ByProvider:   a.byProvider,
		ByThread:     a.byThread,
		Models:       rows,
	}
}

func spendItemCost(cfg config.Config, modelID string, usage event.Usage) (int64, bool) {
	price, ok := config.ModelPrice(cfg, modelID)
	if !ok {
		return 0, false
	}
	counts := model.TokenCounts{
		Input: usage.Input, Output: usage.Output,
		CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite,
	}
	return price.CostMicros(counts), true
}

func splitSpendModel(id string) (string, string) {
	provider, name, err := model.ParseModelID(id)
	if err != nil {
		return "unknown", cmp.Or(id, "unknown")
	}
	return provider, name
}

func addSaturatingMicros(a, b int64) int64 {
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func FormatCostUSD(micros int64) string {
	if micros <= 0 {
		return "0.0000"
	}
	units := micros / 100
	if micros%100 >= 50 && units < math.MaxInt64 {
		units++
	}
	return fmt.Sprintf("%d.%04d", units/10000, units%10000)
}

func AggregateJournalSpend(store *journal.Store, cache *SpendCache, cfg config.Config, threadID string) (SpendLedger, error) {
	if store == nil {
		return ReduceSpend(nil, cfg, threadID), nil
	}
	heads, err := store.Sessions()
	if err != nil {
		return SpendLedger{}, fmt.Errorf("usage: list sessions: %w", err)
	}
	sessions := make(map[string]*CachedSessionSpend, len(heads))
	for _, head := range heads {
		entry, loadErr := cache.loadJournal(store, head.ID, head.HeadSeq)
		if loadErr != nil {
			return SpendLedger{}, loadErr
		}
		sessions[head.ID] = entry
	}
	return ReduceSpend(sessions, cfg, threadID), nil
}

func (h *Host) ThreadSpend(info ThreadInfo) (*CachedSessionSpend, error) {
	return h.spend.loadJournal(h.journal, info.ID, info.Head)
}

func (c *SpendCache) loadJournal(store *journal.Store, id string, head uint64) (*CachedSessionSpend, error) {
	return c.GetOrLoad(id, head, func() ([]event.Seqd, error) {
		return replayJournalSessionEvents(store, id)
	})
}

func replayJournalSessionEvents(store *journal.Store, sessionID string) ([]event.Seqd, error) {
	var records []event.Seqd
	err := store.Replay(sessionID, func(seq uint64, raw []byte) error {
		ev, decErr := event.Decode(raw)
		if decErr != nil {
			return &journal.DamageError{Session: sessionID, Seq: seq}
		}
		records = append(records, event.Seqd{Seq: seq, Event: ev})
		return nil
	})
	if err != nil {
		damage, damaged := errors.AsType[*journal.DamageError](err)
		if !damaged || damage.LineTooLong {
			return records, fmt.Errorf("usage: replay %s: %w", sessionID, err)
		}
	}
	return records, nil
}
