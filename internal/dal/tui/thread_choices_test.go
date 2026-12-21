package tui

import (
	"cmp"
	"context"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func threadChoiceModel(t *testing.T, threads ...rpc.Thread) (model, *fakeCaller) {
	t.Helper()
	return threadChoiceModelAtWidth(t, 80, threads...)
}

func threadChoiceModelAtWidth(t *testing.T, width int, threads ...rpc.Thread) (model, *fakeCaller) {
	t.Helper()
	client := new(fakeCaller)
	m := newTestModel(client, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
	m, _ = drive(t, m, resultMsg{op: "threads", value: &rpc.ThreadListResponse{Data: threads}})
	if m.list == nil {
		t.Fatal("thread list did not open")
	}
	return m, client
}

func searchChoiceModel(t *testing.T, reply string) (model, *resumeSearchCaller) {
	t.Helper()
	client := &resumeSearchCaller{search: func(_ context.Context, _, _ string) (string, error) {
		return reply, nil
	}}
	m := recentResumeList(t, client)
	m = runResumeInput(t, m, tea.PasteMsg{Content: "needle"})
	return m, client
}

func resumedThreadID(t *testing.T, client *fakeCaller) string {
	t.Helper()
	id := ""
	for _, call := range client.calls {
		if call.method == "thread/resume" {
			id = call.params.(rpc.ThreadResumeParams).ThreadID
		}
	}
	if id == "" {
		t.Fatalf("no thread/resume call recorded: %+v", client.calls)
	}
	return id
}

func enterResumes(t *testing.T, m model, client *fakeCaller, want string) {
	t.Helper()
	runResumeInput(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if id := resumedThreadID(t, client); id != want {
		t.Fatalf("Enter resumed %q, want %q", id, want)
	}
}

func choiceRowsContaining(view string, wants ...string) []string {
	var rows []string
	for line := range strings.SplitSeq(stripANSI(view), "\n") {
		matched := true
		for _, want := range wants {
			if !strings.Contains(line, want) {
				matched = false
			}
		}
		if matched {
			rows = append(rows, line)
		}
	}
	return rows
}

func onlyRowContaining(t *testing.T, view string, wants ...string) string {
	t.Helper()
	rows := choiceRowsContaining(view, wants...)
	if len(rows) != 1 {
		t.Fatalf("want one row containing %q, got %v:\n%s", wants, rows, stripANSI(view))
	}
	return rows[0]
}

func assertDimID(t *testing.T, m model, view, id string) {
	t.Helper()
	if want := m.screen.dockTheme().paint(roleDim, id); !strings.Contains(view, want) {
		t.Fatalf("id %q was not painted as secondary dim text:\n%s", id, view)
	}
}

func assertTitleBeforeID(t *testing.T, row, title, id string) {
	t.Helper()
	titleAt, idAt := strings.Index(row, title), strings.Index(row, id)
	if titleAt < 0 || idAt < 0 || titleAt > idAt {
		t.Fatalf("row does not show title %q before secondary id %q: %q", title, id, row)
	}
}

type shownIDCheck struct {
	m          model
	view       string
	row        string
	afterTitle string
	state      string
	displayID  string
	required   bool
}

func afterStateText(row, afterTitle, state string) string {
	_, after, found := strings.Cut(row, cmp.Or(state, afterTitle))
	if !found {
		return ""
	}
	return after
}

func shownIDField(after, displayID string) (shown string, bare bool) {
	for field := range strings.FieldsSeq(after) {
		if field == "..." {
			return "", true
		}
		candidate, _ := strings.CutSuffix(field, "...")
		if shown == "" && candidate != "" && strings.HasPrefix(displayID, candidate) {
			shown = field
		}
	}
	return shown, false
}

func checkShownID(t *testing.T, check shownIDCheck) {
	t.Helper()
	anchor := cmp.Or(check.state, check.afterTitle)
	shown, bare := shownIDField(afterStateText(check.row, check.afterTitle, check.state), check.displayID)
	if bare {
		t.Fatalf("row shows a bare ellipsis instead of an id part or no id after %q: %q", anchor, check.row)
	}
	if shown == "" {
		if check.required {
			t.Fatalf("row does not show any part of id %q after %q: %q", check.displayID, anchor, check.row)
		}
		return
	}
	assertTitleBeforeID(t, check.row, check.afterTitle, shown)
	assertDimID(t, check.m, check.view, shown)
}

func assertRowCellsWithinWidth(t *testing.T, m model, row string, width int) {
	t.Helper()
	if got := m.screen.cells(stripANSI(row)); got > width {
		t.Fatalf("row cell count %d exceeds width %d: %q", got, width, row)
	}
}

func assertViewOmits(t *testing.T, view string, forbidden []string) {
	t.Helper()
	for _, bad := range forbidden {
		if strings.Contains(view, bad) {
			t.Fatalf("view contains forbidden text %q:\n%q", bad, view)
		}
	}
}

func assertFragmentKeepsRow(t *testing.T, m model, fragment, title, displayID string) model {
	t.Helper()
	m, _ = drive(t, m, tea.PasteMsg{Content: fragment})
	if rows := choiceRowsContaining(m.View().Content, title, displayID); len(rows) != 1 {
		t.Fatalf("id fragment %q no longer finds the row: %v", fragment, rows)
	}
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	return m
}

func rowCellColumn(t *testing.T, m model, row, substr string) int {
	t.Helper()
	stripped := stripANSI(row)
	at := strings.Index(stripped, substr)
	if at < 0 {
		t.Fatalf("row %q does not contain %q", stripped, substr)
	}
	return m.screen.cells(stripped[:at])
}

func TestThreadChoiceTitlesAreSanitizedAndIDsResumeExact(t *testing.T) {
	t.Parallel()
	const controlName = "Deploy\x1b]52;c;hidden\a notes\nsecond\tline"
	const controlID = "tx-\x1b]52;c;hidden\a-9"
	cases := []struct {
		name      string
		thread    rpc.Thread
		title     string
		displayID string
		fragment  string
		forbidden []string
	}{
		{name: "named", thread: rpc.Thread{ID: "tx-named", Name: "Fix the parser"}, title: "Fix the parser", displayID: "tx-named"},
		{name: "whitespace name uses collapsed preview", thread: rpc.Thread{ID: "tx-preview", Name: " \t ", Preview: "  first\tmessage\nwith  spaces "}, title: "first message with spaces", displayID: "tx-preview"},
		{name: "preview only is collapsed", thread: rpc.Thread{ID: "tx-2", Preview: "why does\n  the build fail"}, title: "why does the build fail", displayID: "tx-2"},
		{name: "untitled", thread: rpc.Thread{ID: "tx-1"}, title: "Untitled thread", displayID: "tx-1", fragment: "tx"},
		{name: "whitespace only is untitled", thread: rpc.Thread{ID: "tx-blank", Name: " \t", Preview: " \n "}, title: "Untitled thread", displayID: "tx-blank"},
		{name: "control name is sanitized", thread: rpc.Thread{ID: "tx-3", Name: controlName}, title: "Deploy notes second line", displayID: "tx-3", forbidden: []string{"hidden", "\x1b]52"}},
		{name: "control id displays sanitized but resumes original", thread: rpc.Thread{ID: controlID, Name: "Release"}, title: "Release", displayID: "tx--9", forbidden: []string{"hidden", "\x1b]52"}},
		{name: "wide title", thread: rpc.Thread{ID: "tx-wide", Name: "서버 응답 수정"}, title: "서버 응답 수정", displayID: "tx-wide"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, client := threadChoiceModel(t, c.thread)
			view := m.View().Content
			row := onlyRowContaining(t, view, c.displayID)
			assertTitleBeforeID(t, row, c.title, c.displayID)
			assertDimID(t, m, view, c.displayID)
			assertRowCellsWithinWidth(t, m, row, 80)
			assertViewOmits(t, view, c.forbidden)
			if c.fragment != "" {
				m = assertFragmentKeepsRow(t, m, c.fragment, c.title, c.displayID)
			}
			enterResumes(t, m, client, c.thread.ID)
		})
	}
}

func TestThreadChoiceSameTitleDifferentIDsOpenCorrectThread(t *testing.T) {
	t.Parallel()
	m, client := threadChoiceModel(t,
		rpc.Thread{ID: "tx-4", Name: "Release"},
		rpc.Thread{ID: "tx-5", Name: "Release"},
	)
	view := m.View().Content
	onlyRowContaining(t, view, "Release", "tx-4")
	second := onlyRowContaining(t, view, "Release", "tx-5")
	assertTitleBeforeID(t, second, "Release", "tx-5")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	enterResumes(t, m, client, "tx-5")
}

func TestThreadChoiceSearchOnlyUntitledKeepsDimID(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, client := searchChoiceModel(t, `{"data":[{"threadId":"ghost-1","snippet":"found by words"}]}`)
		view := m.View().Content
		assertContains(t, stripANSI(view), "Untitled thread", "found by words")
		row := onlyRowContaining(t, view, "ghost-1")
		assertTitleBeforeID(t, row, "Untitled thread", "ghost-1")
		assertDimID(t, m, view, "ghost-1")
		enterResumes(t, m, &client.fakeCaller, "ghost-1")
	})
}

func TestThreadChoiceSearchSameTitleDifferentIDsOpenCorrectThread(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, client := searchChoiceModel(t, `{"data":[{"threadId":"dep-a","name":"Deployment","snippet":"first excerpt"},{"threadId":"dep-b","name":"Deployment","snippet":"second excerpt"}]}`)
		view := m.View().Content
		onlyRowContaining(t, view, "Deployment", "dep-a")
		onlyRowContaining(t, view, "Deployment", "dep-b")
		m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
		assertContains(t, stripANSI(m.View().Content), "second excerpt")
		enterResumes(t, m, &client.fakeCaller, "dep-b")
	})
}

func assertLongUUIDLayout(t *testing.T, width int) {
	t.Helper()
	const title = "Release notes for autumn"
	const uuid = "550e8400-e29b-41d4-a716-446655440000"
	shortModel, _ := threadChoiceModelAtWidth(t, width, rpc.Thread{ID: "tx-short", Name: title})
	uuidModel, uuidClient := threadChoiceModelAtWidth(t, width, rpc.Thread{ID: uuid, Name: title})
	shortRow := onlyRowContaining(t, shortModel.View().Content, "Release")
	uuidView := uuidModel.View().Content
	uuidRow := onlyRowContaining(t, uuidView, "Release")
	if width >= 60 {
		if !strings.Contains(uuidRow, title) {
			t.Fatalf("width %d: row does not show the full title %q that fits: %q", width, title, uuidRow)
		}
	} else if !strings.Contains(uuidRow, "Release notes ...") || strings.Index(uuidRow, "...") > strings.Index(uuidRow, "Unknown") {
		t.Fatalf("width %d: row does not show a usable clipped title before the Unknown state: %q", width, uuidRow)
	}
	assertRowCellsWithinWidth(t, shortModel, shortRow, width)
	assertRowCellsWithinWidth(t, uuidModel, uuidRow, width)
	checkShownID(t, shownIDCheck{m: uuidModel, view: uuidView, row: uuidRow, afterTitle: "Release", displayID: uuid, state: "Unknown", required: width >= 60})
	shortStateAt := rowCellColumn(t, shortModel, shortRow, "Unknown")
	if got := rowCellColumn(t, uuidModel, uuidRow, "Unknown"); got != shortStateAt {
		t.Fatalf("width %d: Unknown starts at cell %d in uuid row, want same column %d as short-id row", width, got, shortStateAt)
	}
	enterResumes(t, uuidModel, uuidClient, uuid)
}

func TestThreadChoiceLongUUIDKeepsTitleAndStateColumns(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80} {
		assertLongUUIDLayout(t, width)
	}
}

func TestThreadChoiceHangulTitleAndSingleCellIDFitAtNarrowWidth(t *testing.T) {
	t.Parallel()
	const (
		uuid        = "550e8400-e29b-41d4-a716-446655440000"
		hangulTitle = "서버 응답 수정"
	)
	threads := []rpc.Thread{
		{ID: uuid, Name: hangulTitle},
		{ID: "z", Name: "Q"},
	}
	m, client := threadChoiceModelAtWidth(t, 40, threads...)
	view := m.View().Content
	hangulRow := onlyRowContaining(t, view, hangulTitle)
	assertRowCellsWithinWidth(t, m, hangulRow, 40)
	qRow := onlyRowContaining(t, view, "Q ", "Unknown")
	assertTitleBeforeID(t, qRow, "Q", "z")
	hangulStateAt := rowCellColumn(t, m, hangulRow, "Unknown")
	qStateAt := rowCellColumn(t, m, qRow, "Unknown")
	if qStateAt != hangulStateAt {
		t.Fatalf("Unknown starts at cell %d in Q row, want same column %d as Hangul row", qStateAt, hangulStateAt)
	}
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	enterResumes(t, m, client, "z")
	freshModel, freshClient := threadChoiceModelAtWidth(t, 40, threads...)
	enterResumes(t, freshModel, freshClient, uuid)
}

func TestThreadChoiceSearchByIDFragmentResumesExactUUID(t *testing.T) {
	t.Parallel()
	const uuid = "550e8400-e29b-41d4-a716-446655440000"
	m, client := threadChoiceModelAtWidth(t, 80,
		rpc.Thread{ID: uuid, Name: "Quarterly report"},
		rpc.Thread{ID: "tx-9", Name: "Quarterly report"},
	)
	m, _ = drive(t, m, tea.PasteMsg{Content: "a716-4466"})
	view := m.View().Content
	row := onlyRowContaining(t, view, "Quarterly report")
	if extra := choiceRowsContaining(view, "Quarterly report", "tx-9"); len(extra) != 0 {
		t.Fatalf("id fragment search also shows rows with tx-9: %v:\n%s", extra, stripANSI(view))
	}
	checkShownID(t, shownIDCheck{m: m, view: view, row: row, afterTitle: "Quarterly report", displayID: uuid, state: "Unknown", required: true})
	assertRowCellsWithinWidth(t, m, row, 80)
	enterResumes(t, m, client, uuid)
}

func TestThreadChoiceWideHangulIDNeverShowsBareEllipsis(t *testing.T) {
	t.Parallel()
	const (
		title    = "Deployment notes for the autumn launch window soon"
		hangulID = "서버응답수정"
	)
	m, client := threadChoiceModelAtWidth(t, 80, rpc.Thread{ID: hangulID, Name: title})
	view := m.View().Content
	row := onlyRowContaining(t, view, title)
	if !strings.Contains(row, "Unknown") {
		t.Fatalf("row does not show Unknown state: %q", row)
	}
	assertRowCellsWithinWidth(t, m, row, 80)
	if strings.Contains(row, hangulID) || strings.Contains(row, "...") {
		t.Fatalf("wide id %q must be omitted instead of shown in full or as an ellipsis at this width: %q", hangulID, row)
	}
	enterResumes(t, m, client, hangulID)
}

func TestThreadChoiceSearchHitWithUUIDKeepsTitleSnippetAndExactID(t *testing.T) {
	t.Parallel()
	const uuid = "550e8400-e29b-41d4-a716-446655440000"
	synctest.Test(t, func(t *testing.T) {
		m, client := searchChoiceModel(t, `{"data":[{"threadId":"550e8400-e29b-41d4-a716-446655440000","name":"Deployment notes for the autumn launch window","snippet":"excerpt about servers"}]}`)
		view := m.View().Content
		assertContains(t, stripANSI(view), "excerpt about servers")
		row := onlyRowContaining(t, view, "Deployment notes")
		checkShownID(t, shownIDCheck{m: m, view: view, row: row, afterTitle: "Deployment notes for the autumn launch window", displayID: uuid, required: true})
		assertRowCellsWithinWidth(t, m, row, 80)
		enterResumes(t, m, &client.fakeCaller, uuid)
	})
}
