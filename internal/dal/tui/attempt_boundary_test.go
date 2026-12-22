package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func attemptItemStartedMsg() notificationMsg {
	return newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`))
}

func attemptDeltaMsg(text string) notificationMsg {
	return newNotification("item/agentMessage/delta", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":%q}`, text)))
}

func attemptCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"agentMessage","id":"a1","text":%q}}`, text)))
}

func freshItemStartedMsg() notificationMsg {
	return newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a2","text":""}}`))
}

func freshItemDeltaMsg(text string) notificationMsg {
	return newNotification("item/agentMessage/delta", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","itemId":"a2","delta":%q}`, text)))
}

func freshItemCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"agentMessage","id":"a2","text":%q}}`, text)))
}

func retryFailureMsg() notificationMsg {
	return newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":true,"error":{"message":"model request failed (retry, status 503); retry 1 in 1000 ms"}}`))
}

func retryWaitMsg() notificationMsg {
	return newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":1000}`))
}

func attemptModel(t *testing.T) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, attemptItemStartedMsg())
	return m
}

func entryContaining(t *testing.T, m model, mark string) string {
	t.Helper()
	for _, text := range entryTexts(m.out.entries) {
		if strings.Contains(text, mark) {
			return text
		}
	}
	t.Fatalf("no committed entry contains %q; entries:\n%s", mark, strings.Join(entryTexts(m.out.entries), "\n---\n"))
	return ""
}

func assertEntryCount(t *testing.T, m model, mark string, want int) {
	t.Helper()
	entries := entryTexts(m.out.entries)
	if got := strings.Count(strings.Join(entries, "\n"), mark); got != want {
		t.Fatalf("%q occurs %d times in entries %q, want %d", mark, got, entries, want)
	}
}

func assertLiveRowsOmit(t *testing.T, m model, mark string) {
	t.Helper()
	if joined := strings.Join(pendingRows(m), "\n"); strings.Contains(joined, mark) {
		t.Fatalf("live rows contain the stale replay %q: %q", mark, joined)
	}
	if row := liveRowText(m); strings.Contains(row, mark) {
		t.Fatalf("live row contains the stale replay %q: %q", mark, row)
	}
}

func TestRetryFailureSeparatesLiveAttemptTail(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("first attempt\n\nalpha-tail"))
	m, _ = drive(t, m, retryFailureMsg())
	if !m.noticeRetry || m.noticeError {
		t.Fatalf("retry failure notice = %q, error %t, want a plain retry notice", m.notice, m.noticeError)
	}
	before := entryTexts(m.out.entries)
	m, _ = drive(t, m, attemptDeltaMsg("beta-head\n\nsecond line\n"))
	m, _ = drive(t, m, attemptCompletedMsg("beta-head\n\nsecond line\n"))
	if first := entryContaining(t, m, "alpha-tail"); strings.Contains(first, "beta-head") {
		t.Fatalf("failed attempt entry glued to the new attempt: %q", first)
	}
	if second := entryContaining(t, m, "beta-head"); strings.Contains(second, "alpha-tail") {
		t.Fatalf("new attempt entry contains the failed attempt tail: %q", second)
	}
	if got := entryTexts(m.out.entries); len(got) < len(before) || !slices.Equal(got[:len(before)], before) {
		t.Fatalf("committed entries changed after the retry: before %q, after %q", before, got)
	}
}

func TestRetryWaitTicksAndDuplicateRetryDoNotSeparate(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("hel"))
	for range 3 {
		m, _ = drive(t, m, retryWaitMsg())
	}
	m, _ = drive(t, m, attemptDeltaMsg("lo world\n\n"))
	m, _ = drive(t, m, attemptCompletedMsg("hello world\n\n"))
	for _, text := range entryTexts(m.out.entries) {
		if strings.Contains(text, "hel") && !strings.Contains(text, "hello") {
			t.Fatalf("retry wait tick split the attempt: %q", text)
		}
	}
	entryContaining(t, m, "hello world")

	for _, width := range []int{40, 160} {
		checkDuplicateRetry(t, width)
	}
}

func checkDuplicateRetry(t *testing.T, width int) {
	t.Helper()
	dup := attemptModel(t)
	dup.screen.width = width
	dup, _ = drive(t, dup, attemptDeltaMsg("kept\n\ntail"))
	dup, _ = drive(t, dup, retryFailureMsg())
	entries := len(dup.out.entries)
	if width == 40 && !dup.noticePrinted {
		t.Fatal("narrow retry notice did not overflow")
	}
	dup, _ = drive(t, dup, retryFailureMsg())
	if len(dup.out.entries) != entries {
		t.Fatalf("duplicate retry failure committed %d extra entries", len(dup.out.entries)-entries)
	}
	if !dup.noticeRetry || dup.noticeError {
		t.Fatalf("after duplicate retry failure notice = %q, error %t, want the retry notice", dup.notice, dup.noticeError)
	}
	dup, _ = drive(t, dup, attemptDeltaMsg("fresh "))
	dup, _ = drive(t, dup, retryFailureMsg())
	dup, _ = drive(t, dup, attemptDeltaMsg("attempt\n\n"))
	dup, _ = drive(t, dup, attemptCompletedMsg("fresh attempt\n\n"))
	entryContaining(t, dup, "fresh attempt")
}

func TestSettledItemReplayAfterRetryDoesNotOpenNewAttempt(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("attempt one\n\n"))
	m, _ = drive(t, m, attemptCompletedMsg("attempt one\n\n"))
	before := entryTexts(m.out.entries)
	m, _ = drive(t, m, retryFailureMsg())
	afterRetry := entryTexts(m.out.entries)
	m, _ = drive(t, m, attemptItemStartedMsg())
	m, _ = drive(t, m, attemptDeltaMsg("stale replay tail\n\n"))
	assertLiveRowsOmit(t, m, "stale replay")
	m, _ = drive(t, m, attemptCompletedMsg("stale replay tail\n\n"))
	m, _ = drive(t, m, attemptCompletedMsg("stale replay tail\n\n"))
	entries := entryTexts(m.out.entries)
	if !slices.Equal(entries, afterRetry) {
		t.Fatalf("replayed events for the finished item changed the entries: after retry %q, after replay %q", afterRetry, entries)
	}
	if len(entries) < len(before) || !slices.Equal(entries[:len(before)], before) {
		t.Fatalf("pre-retry entries changed after the replay: before %q, after %q", before, entries)
	}
	m, _ = drive(t, m, freshItemStartedMsg())
	m, _ = drive(t, m, freshItemDeltaMsg("fresh attempt\n\n"))
	m, _ = drive(t, m, freshItemCompletedMsg("fresh attempt\n\n"))
	m, _ = drive(t, m, freshItemCompletedMsg("fresh attempt\n\n"))
	if first := entryContaining(t, m, "attempt one"); strings.Contains(first, "fresh attempt") {
		t.Fatalf("fresh item entry glued to the finished item: %q", first)
	}
	assertEntryCount(t, m, "attempt one", 1)
	assertEntryCount(t, m, "fresh attempt", 1)
	assertEntryCount(t, m, "stale replay", 0)
	m, _ = drive(t, m, turnCompletedMsg())
	m, _ = drive(t, m, secondTurnStartedMsg())
	m, _ = drive(t, m, secondTurnDeltaMsg("later turn attempt\n\n"))
	m, _ = drive(t, m, secondTurnCompletedMsg("later turn attempt\n\n"))
	if fresh := entryContaining(t, m, "fresh attempt"); strings.Contains(fresh, "later turn attempt") {
		t.Fatalf("later turn entry glued to the fresh item: %q", fresh)
	}
	assertEntryCount(t, m, "later turn attempt", 1)
}

func settledReasoningCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"reasoning","id":"r1","text":%q}}`, text)))
}

func freshReasoningCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"reasoning","id":"r2","text":%q}}`, text)))
}

func laterTurnReasoningCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-2","completedAtMs":2,"item":{"type":"reasoning","id":"r1","text":%q}}`, text)))
}

func TestSettledNonAnswerItemReplayAfterRetryPrintsNoSecondRecord(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, settledReasoningCompletedMsg("reason one"))
	assertEntryCount(t, m, "reason one", 1)
	m, _ = drive(t, m, retryFailureMsg())
	afterRetry := entryTexts(m.out.entries)
	m, _ = drive(t, m, settledReasoningCompletedMsg("reason two"))
	m, _ = drive(t, m, settledReasoningCompletedMsg("reason two"))
	entries := entryTexts(m.out.entries)
	if !slices.Equal(entries, afterRetry) {
		t.Fatalf("replayed completions for the finished reasoning item changed the entries: after retry %q, after replay %q", afterRetry, entries)
	}
	assertEntryCount(t, m, "reason one", 1)
	assertEntryCount(t, m, "reason two", 0)
	m, _ = drive(t, m, freshReasoningCompletedMsg("reason fresh"))
	if first := entryContaining(t, m, "reason one"); strings.Contains(first, "reason fresh") {
		t.Fatalf("fresh reasoning entry glued to the finished item: %q", first)
	}
	assertEntryCount(t, m, "reason fresh", 1)
	m, _ = drive(t, m, turnCompletedMsg())
	m, _ = drive(t, m, secondTurnStartedMsg())
	m, _ = drive(t, m, laterTurnReasoningCompletedMsg("reason later turn"))
	if fresh := entryContaining(t, m, "reason fresh"); strings.Contains(fresh, "reason later turn") {
		t.Fatalf("later turn reasoning entry glued to the fresh item: %q", fresh)
	}
	assertEntryCount(t, m, "reason later turn", 1)
}

func TestRetryBoundaryKeepsSplitUTF8AndDropsPartialTail(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	m.thread.id = "t1"
	m.thread.turnID = "turn-1"
	item := m.liveItem("t1", "turn-1", "a1")
	item.Type = "agentMessage"
	m.streamAnswer("t1", item, []byte("caf\xc3"))
	m.streamAnswer("t1", item, []byte("\xa9 done\n\nnext \xe2\x82"))
	if err := m.applyError(retryFailureMsg().params); err != nil {
		t.Fatalf("retry failure: %v", err)
	}
	m.streamAnswer("t1", item, []byte("\xacuro\n\n"))
	joined := strings.Join(pendingRows(m), "\n")
	if !strings.Contains(joined, "café done") {
		t.Fatalf("committed rows = %q, want the split é preserved in café done", joined)
	}
	if strings.Contains(joined, "next€uro") || strings.Contains(joined, "next €uro") {
		t.Fatalf("committed rows glued the partial UTF-8 tail to the new attempt: %q", joined)
	}
	for _, row := range pendingRows(m) {
		if strings.Contains(row, "next") && strings.Contains(row, "uro") {
			t.Fatalf("row %q joins the failed tail to the new attempt", row)
		}
	}
}

func TestPlanSnapshotsLabelActualOrdinalAndIgnoreStaleTurn(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 40), "turn/started", "inProgress")
	m = planUpdate(t, m, `[{"step":"read the test","status":"inProgress"}]`)
	m = planUpdate(t, m, `[{"step":"read the test","status":"completed"}]`)
	if got := entryText(t, m, "plan:turn-1:0"); !strings.Contains(got, "Plan at update 1") {
		t.Fatalf("first plan snapshot = %q, want Plan at update 1", got)
	}
	if got := entryText(t, m, "plan:turn-1:1"); !strings.Contains(got, "Plan at update 2") {
		t.Fatalf("second plan snapshot = %q, want Plan at update 2", got)
	}
	keys := planKeys(m)
	m = rawUpdate(t, m, newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-OLD","plan":[{"step":"stale step","status":"pending"}]}`)))
	if got := planKeys(m); !slices.Equal(got, keys) {
		t.Fatalf("stale plan changed snapshots: before %v, after %v", keys, got)
	}
	for _, text := range entryTexts(m.out.entries) {
		if strings.Contains(text, "stale step") {
			t.Fatalf("stale plan snapshot was committed: %q", text)
		}
	}
	m = planUpdate(t, m, `[{"step":"read the test","status":"completed"}]`)
	if got := planKeys(m); !slices.Equal(got, keys) {
		t.Fatalf("redelivered plan changed snapshots: before %v, after %v", keys, got)
	}
	for _, text := range entryTexts(m.out.entries) {
		if strings.Contains(text, "Plan at update 3") {
			t.Fatalf("redelivered plan committed a third snapshot: %q", text)
		}
	}
}

func secondTurnStartedMsg() notificationMsg {
	return newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-2","items":[],"status":"inProgress"}}`))
}

func secondTurnRetryFailureMsg() notificationMsg {
	return newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-2","willRetry":true,"error":{"message":"model request failed (retry, status 503); retry 1 in 1000 ms"}}`))
}

func secondTurnDeltaMsg(text string) notificationMsg {
	return newNotification("item/agentMessage/delta", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-2","itemId":"a1","delta":%q}`, text)))
}

func secondTurnCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-2","completedAtMs":2,"item":{"type":"agentMessage","id":"a1","text":%q}}`, text)))
}

func TestRetrySeparatesAttemptsInLaterTurnWithSameMessage(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptCompletedMsg("turn one first"))
	m, _ = drive(t, m, retryFailureMsg())
	m, _ = drive(t, m, attemptCompletedMsg("turn one second"))
	m, _ = drive(t, m, turnCompletedMsg())
	m, _ = drive(t, m, secondTurnStartedMsg())
	m, _ = drive(t, m, secondTurnDeltaMsg("turn two first"))
	before := entryTexts(m.out.entries)
	m, _ = drive(t, m, secondTurnRetryFailureMsg())
	m, _ = drive(t, m, secondTurnDeltaMsg("turn two second"))
	m, _ = drive(t, m, secondTurnRetryFailureMsg())
	m, _ = drive(t, m, secondTurnCompletedMsg("turn two second"))
	entries := entryTexts(m.out.entries)
	joined := strings.Join(entries, "\n")
	for _, text := range []string{"turn one first", "turn two first", "turn two second"} {
		if got := strings.Count(joined, text); got != 1 {
			t.Fatalf("after turn two retry %q occurs %d times in entries %q, want exactly once", text, got, entries)
		}
	}
	assertEntryCount(t, m, "turn one second", 0)
	for _, text := range entries {
		if strings.Contains(text, "turn two first") && strings.Contains(text, "turn two second") {
			t.Fatalf("turn two retry glued both attempts in one entry: %q", text)
		}
	}
	if len(entries) < len(before) || !slices.Equal(entries[:len(before)], before) {
		t.Fatalf("pre-retry entries changed after the turn two retry: before %q, after %q", before, entries)
	}
}

func TestRetryReplayOfSealedPrefixThenSuffixPrintsSuffixOnce(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("mosaic mosaic "))
	m, _ = drive(t, m, retryFailureMsg())
	sealed := entryTexts(m.out.entries)
	entryContaining(t, m, "mosaic mosaic")
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, attemptItemStartedMsg())
	m, _ = drive(t, m, attemptDeltaMsg("mosaic mosaic "))
	m, _ = drive(t, m, attemptDeltaMsg("window"))
	m, _ = drive(t, m, attemptCompletedMsg("mosaic mosaic window"))
	entries := entryTexts(m.out.entries)
	if len(entries) < len(sealed) || !slices.Equal(entries[:len(sealed)], sealed) {
		t.Fatalf("sealed entries changed after the replay: sealed %q, after %q", sealed, entries)
	}
	joined := strings.Join(entries, "\n")
	if got := strings.Count(joined, "mosaic"); got != 2 {
		t.Fatalf("%q occurs %d times in entries %q, want 2", "mosaic", got, entries)
	}
	if got := strings.Count(joined, "window"); got != 1 {
		t.Fatalf("%q occurs %d times in entries %q, want 1", "window", got, entries)
	}
	m, _ = drive(t, m, freshItemStartedMsg())
	m, _ = drive(t, m, freshItemDeltaMsg("mosaic mosaic window"))
	m, _ = drive(t, m, freshItemCompletedMsg("mosaic mosaic window"))
	entries = entryTexts(m.out.entries)
	joined = strings.Join(entries, "\n")
	if got := strings.Count(joined, "mosaic"); got != 4 {
		t.Fatalf("%q occurs %d times in entries %q, want 4", "mosaic", got, entries)
	}
	if got := strings.Count(joined, "window"); got != 2 {
		t.Fatalf("%q occurs %d times in entries %q, want 2", "window", got, entries)
	}
}

func TestRetryBoundaryCompletionWithRemixedStreamDoesNotReprintFinal(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("ledger"))
	m, _ = drive(t, m, attemptDeltaMsg("quill "))
	m, _ = drive(t, m, attemptItemStartedMsg())
	m, _ = drive(t, m, retryFailureMsg())
	sealed := entryTexts(m.out.entries)
	entryContaining(t, m, "quill")
	m, _ = drive(t, m, attemptCompletedMsg("quill ledger"))
	entries := entryTexts(m.out.entries)
	if len(entries) < len(sealed) || !slices.Equal(entries[:len(sealed)], sealed) {
		t.Fatalf("sealed entries changed after completion: sealed %q, after %q", sealed, entries)
	}
	assertEntryCount(t, m, "quill", 1)
}

type divergentRetryCase struct {
	name       string
	prev       string
	deltas     []string
	completion string
	want       string
	stale      string
}

func driveDivergentRetry(t *testing.T, tc divergentRetryCase) (model, []string) {
	t.Helper()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg(tc.prev))
	m, _ = drive(t, m, retryFailureMsg())
	sealed := entryTexts(m.out.entries)
	entryContaining(t, m, strings.TrimSpace(tc.prev))
	m, _ = drive(t, m, attemptItemStartedMsg())
	for _, delta := range tc.deltas {
		m, _ = drive(t, m, attemptDeltaMsg(delta))
	}
	m, _ = drive(t, m, attemptCompletedMsg(tc.completion))
	return m, sealed
}

func assertDivergentRetry(t *testing.T, tc divergentRetryCase, m model, sealed []string) {
	t.Helper()
	entries := entryTexts(m.out.entries)
	if len(entries) < len(sealed) || !slices.Equal(entries[:len(sealed)], sealed) {
		t.Fatalf("%s: sealed entries changed: sealed %q, after %q", tc.name, sealed, entries)
	}
	if joined := strings.Join(entries, "\n"); !utf8.ValidString(joined) {
		t.Fatalf("%s: entries are not valid UTF-8: %q", tc.name, joined)
	}
	fresh := entryContaining(t, m, tc.want)
	if strings.Contains(fresh, tc.stale) {
		t.Fatalf("%s: fresh entry %q contains stale %q", tc.name, fresh, tc.stale)
	}
	assertEntryCount(t, m, tc.want, 1)
	if tc.name == "full prefix replay then suffix" {
		assertEntryCount(t, m, "mosaic", 2)
	}
}

func TestRetryDivergentFreshAnswerRetainsWholeEnteredText(t *testing.T) {
	t.Parallel()
	cases := []divergentRetryCase{
		{name: "english split after a shared prefix", prev: "a quiet morning", deltas: []string{"a quiet ", "evening\n\n"}, completion: "a quiet evening\n\n", want: "a quiet evening", stale: "morning"},
		{name: "english single delta after a shared prefix", prev: "a quiet morning", deltas: []string{"a quiet evening\n\n"}, completion: "a quiet evening\n\n", want: "a quiet evening", stale: "morning"},
		{name: "cjk split after a shared prefix", prev: "가나다", deltas: []string{"가", "나무\n\n"}, completion: "가나무\n\n", want: "가나무", stale: "다"},
		{name: "composed unicode sharing a lead byte", prev: "Élan", deltas: []string{"Ève\n\n"}, completion: "Ève\n\n", want: "Ève", stale: "lan"},
		{name: "shorter divergent answer at completion", prev: "a quiet morning", deltas: []string{"a quiet "}, completion: "a quiet eve\n\n", want: "a quiet eve", stale: "morning"},
		{name: "full prefix replay then suffix", prev: "mosaic mosaic ", deltas: []string{"mosaic mosaic ", "window\n\n"}, completion: "mosaic mosaic window\n\n", want: "window", stale: "mosaic"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, sealed := driveDivergentRetry(t, tc)
			assertDivergentRetry(t, tc, m, sealed)
		})
	}
}
