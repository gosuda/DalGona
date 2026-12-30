package tui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestCommandReviewRetainsEveryLineAcrossFormerPreviewBoundary(t *testing.T) {
	t.Parallel()
	for _, count := range []int{9, 10, 11, 12, 13} {
		m := rawUpdate(t, verbosityModel(t, "medium"), commandOutput("seq", numberedOutput(count)))
		preview := strings.Join(pendingRows(m), "\n")
		review := entryText(t, m, fixtureItemKey("c-seq"))
		for i := 1; i <= count; i++ {
			line := fmt.Sprintf("out-%02d", i)
			if strings.Contains(preview, line) || strings.Count(review, line) != 1 {
				t.Fatalf("%d lines: misplaced %s in summary %q or review %q", count, line, preview, review)
			}
		}
	}
}

func TestEvictedCommandFailureUsesOnlyVisibleTail(t *testing.T) {
	t.Parallel()
	const notice = "[output truncated: 65546 bytes total; full output: runs/exec/out; page it with read offset/limit]"
	for _, retained := range []string{"bad target\nlater line", " \n[file#ABCD]"} {
		m := holdPrints(rowModel(t, 80))
		m = notifyItem(t, m, "item/started", `{"type":"commandExecution","id":"c","command":"check","target":"check","status":"inProgress"}`)
		tail := retained + strings.Repeat("\n", (64<<10)-len(retained))
		m = rawUpdate(t, m, toolOutputDelta(t, "discarded\n"+tail))
		m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"c","status":"failed","target":"check","exitCode":2,"aggregatedOutput":`+strconv.Quote(tail+"\n"+notice)+`,"outputSpill":{"path":"blobs/c","bytes":65546,"sha256":"c"}}`)
		chunk, _ := m.nextChunk(24)
		cells := toolCells(t, chunk, 80, 24)
		review := entryText(t, m, fixtureItemKey("c"))
		assertContains(t, cells, "Failed", "check", "exit 2")
		assertContains(t, review, "full output spilled to blobs/c")
		if strings.Contains(review, "discarded") || strings.Contains(cells, "unavailable") || strings.Contains(cells, "bad target") {
			t.Fatalf("evicted prefix or review-only content leaked: %q / %q", cells, review)
		}
		if strings.HasPrefix(retained, "bad target") {
			assertContains(t, cells, "check · later line")
			assertContains(t, review, "bad target", "later line")
		} else if strings.Contains(cells, " · ") {
			t.Fatalf("blank or hidden output became a diagnostic: %q", cells)
		}
	}
}

func TestReviewWrapPreservesWideCombiningOutputAtRightMargin(t *testing.T) {
	t.Parallel()
	for _, width := range []int{59, 60, 61} {
		const cluster = "界e\u0301"
		m := rawUpdate(t, rowModel(t, width), commandOutput("seq", strings.Repeat(cluster, 20)))
		m = rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
		view := ansi.Strip(m.View().Content)
		var body strings.Builder
		for row := range strings.SplitSeq(view, "\n") {
			if strings.ContainsAny(row, "界\u0301") {
				if !strings.HasPrefix(row, "  ") || ansi.StringWidth(row) > width || strings.HasPrefix(strings.TrimSpace(row), "\u0301") {
					t.Fatalf("%d cells: broken margin or detached mark in %q", width, row)
				}
				body.WriteString(strings.TrimSpace(row))
			}
		}
		if body.String() != strings.Repeat(cluster, 20) {
			t.Fatalf("%d cells: review lost output: %q", width, view)
		}
	}
}
