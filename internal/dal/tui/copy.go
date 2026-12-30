package tui

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	copyKind  = "copy"
	copyTitle = "Copy to the clipboard"
	copyLimit = 1 << 20
)

const (
	copiedAnswer  = "answer"
	copiedCode    = "code block"
	copiedCommand = "command"
)

type copyTarget struct {
	what       string
	label      string
	text       string
	threadID   string
	itemID     string
	generation string
	dialect    int
	spans      []rpc.DocumentSpan
	lines      int
}

type copySeqEntry struct {
	command *copyTarget
	agent   int
}

type copyWait struct {
	threadID string
	items    []rpc.Item
	seq      []copySeqEntry
	groups   [][]copyTarget
	index    int
	mode     string
}

type copyFetch struct {
	id         int
	target     copyTarget
	spanIndex  int
	chunkStart int
	buf        []byte
}

func (m *model) copyCommand(argument string) tea.Cmd {
	if argument != "" && argument != "code" && argument != "cmd" {
		m.noticef("usage: /copy, /copy code, or /copy cmd")
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	params := rpc.ThreadReadParams{ThreadID: m.thread.id, IncludeTurns: true}
	if argument == "" {
		return m.listCall(copyKind, "thread/read", params, new(rpc.ThreadReadResponse))
	}
	return m.call("copyLatest", "thread/read", params, new(rpc.ThreadReadResponse), argument)
}

func (m *model) applyCopy(msg resultMsg) tea.Cmd {
	response, ok := msg.value.(*rpc.ThreadReadResponse)
	if !ok {
		return m.unexpectedResult("thread")
	}
	if response.Thread.ID != m.thread.id {
		return nil
	}
	if msg.op != "copyLatest" && m.staleListReply(msg) {
		return nil
	}
	mode := ""
	if msg.op == "copyLatest" {
		mode = msg.text
	}
	wait := m.newCopyWaitMode(response.Thread.Turns, mode)
	wait.mode = mode
	m.live.copyWait = wait
	return m.kickCopyWait()
}

func (m *model) newCopyWait(turns []rpc.Turn) *copyWait {
	return m.newCopyWaitMode(turns, "")
}

func (m *model) newCopyWaitMode(turns []rpc.Turn, mode string) *copyWait {
	wait := &copyWait{threadID: m.thread.id}
	separator := m.iconSet().separator
	for ti := len(turns) - 1; ti >= 0; ti-- {
		items := turns[ti].Items
		for ii := len(items) - 1; ii >= 0; ii-- {
			item := items[ii]
			switch {
			case item.Type == rpc.KindAgent && !textinput.Blank(item.Text) && mode != "cmd":
				wait.seq = append(wait.seq, copySeqEntry{agent: len(wait.items)})
				wait.items = append(wait.items, item)
				wait.groups = append(wait.groups, nil)
			case item.Type == rpc.KindCommand && !textinput.Blank(item.Command):
				target := copyTarget{
					what: copiedCommand, text: item.Command,
					label: copyLabel("Command", item.Command, separator),
					lines: len(textLines(item.Command)),
				}
				wait.seq = append(wait.seq, copySeqEntry{command: &target})
			}
		}
	}
	return wait
}

func (m *model) kickCopyWait() tea.Cmd {
	wait := m.live.copyWait
	if wait == nil {
		return nil
	}
	for wait.index < len(wait.items) {
		item := wait.items[wait.index]
		doc := m.docFor(wait.threadID, item.ID)
		if doc.started {
			wait.groups[wait.index] = m.copyTargetsFromDoc(doc, item.Text)
			wait.index++
			continue
		}
		return m.fetchDocumentForCopy(doc)
	}
	m.live.copyWait = nil
	return m.finishCopyWait(wait)
}

func (m *model) advanceCopyWait(doc *docState) tea.Cmd {
	wait := m.live.copyWait
	if wait == nil || wait.index >= len(wait.items) {
		return nil
	}
	item := wait.items[wait.index]
	if item.ID != doc.itemID || wait.threadID != doc.threadID {
		return nil
	}
	if doc.started {
		wait.groups[wait.index] = m.copyTargetsFromDoc(doc, item.Text)
	}
	wait.index++
	return m.kickCopyWait()
}

func (m *model) finishCopyWait(wait *copyWait) tea.Cmd {
	var targets []copyTarget
	for _, entry := range wait.seq {
		if entry.command != nil {
			targets = append(targets, *entry.command)
			continue
		}
		targets = append(targets, wait.groups[entry.agent]...)
	}
	if wait.mode != "" {
		return m.copyLatest(targets, wait.mode)
	}
	if len(targets) == 0 {
		m.noticef("nothing to copy yet; send a prompt first")
		return nil
	}
	list := &listPanel{kind: copyKind, title: copyTitle, copies: targets}
	for i, target := range targets {
		list.items = append(list.items, listItem{id: strconv.Itoa(i), label: target.label, detail: pluralText(target.lines, "line")})
	}
	m.openList(list)
	return nil
}

func (m *model) copyLatest(targets []copyTarget, argument string) tea.Cmd {
	what := copiedCode
	if argument == "cmd" {
		what = copiedCommand
	}
	for _, target := range targets {
		if target.what == what {
			return m.sendToClipboard(target)
		}
	}
	m.noticef("no %s to copy yet", what)
	return nil
}

func (m *model) copyChosen(item listItem) tea.Cmd {
	targets := m.list.copies
	m.closeList()
	index, err := strconv.Atoi(item.id)
	if err != nil || index < 0 || index >= len(targets) {
		return nil
	}
	return m.sendToClipboard(targets[index])
}

func (m *model) sendToClipboard(target copyTarget) tea.Cmd {
	if len(target.spans) == 0 {
		if len(target.text) > copyLimit {
			m.errorf("%s is %s; clipboard limit: 1 MiB; ask the agent to write it to a file", target.what, overLimitSize(len(target.text), copyLimit))
			return nil
		}
		m.copySeq++
		m.live.copyFetch = nil
		m.noticef("sent %s to the terminal clipboard%s%s", target.what, m.iconSet().separator, pluralText(target.lines, "line"))
		return tea.SetClipboard(target.text)
	}
	total := 0
	for _, span := range target.spans {
		total += span.End - span.Start
	}
	if total > copyLimit {
		m.errorf("%s is %s; clipboard limit: 1 MiB; ask the agent to write it to a file", target.what, overLimitSize(total, copyLimit))
		return nil
	}
	m.copySeq++
	m.live.copyFetch = &copyFetch{id: m.copySeq, target: target, chunkStart: target.spans[0].Start}
	return m.sourceCall()
}

func (m *model) sourceCall() tea.Cmd {
	fetch := m.live.copyFetch
	span := fetch.target.spans[fetch.spanIndex]
	end := min(fetch.chunkStart+rpc.DocumentSourceChunkLimit, span.End)
	params := rpc.DocumentSourceParams{
		ThreadID: fetch.target.threadID, ItemID: fetch.target.itemID,
		Generation: fetch.target.generation, DialectRevision: fetch.target.dialect,
		Span: rpc.DocumentSpan{Start: fetch.chunkStart, End: end},
	}
	reply := resultMsg{op: "docSource", value: new(docSourceReply), text: fetch.target.itemID, copyID: fetch.id}
	return m.callRPC(rpc.MethodDocumentSource, params, reply)
}

func (m *model) applySourceResult(msg resultMsg) tea.Cmd {
	fetch := m.live.copyFetch
	if fetch == nil || msg.copyID != fetch.id {
		return nil
	}
	if msg.err != nil {
		m.live.copyFetch = nil
		m.errorf("Copy failed: %s", failureCause(msg.err))
		return nil
	}
	reply, ok := msg.value.(*docSourceReply)
	if !ok {
		m.live.copyFetch = nil
		return nil
	}
	return m.applyValidSourceResult(fetch, reply.result)
}

func (m *model) applyValidSourceResult(fetch *copyFetch, result rpc.DocumentSourceResult) tea.Cmd {
	span := fetch.target.spans[fetch.spanIndex]
	end := min(fetch.chunkStart+rpc.DocumentSourceChunkLimit, span.End)
	if !sourceReplyMatches(fetch, result, end) {
		m.live.copyFetch = nil
		m.errorf("Copy failed: source reply did not match the requested span")
		return nil
	}
	fetch.buf = append(fetch.buf, result.Source...)
	if end < span.End {
		fetch.chunkStart = end
		return m.sourceCall()
	}
	if fetch.spanIndex+1 < len(fetch.target.spans) {
		if len(fetch.buf) == 0 || fetch.buf[len(fetch.buf)-1] != '\n' {
			fetch.buf = append(fetch.buf, '\n')
		}
		fetch.spanIndex++
		fetch.chunkStart = fetch.target.spans[fetch.spanIndex].Start
		return m.sourceCall()
	}
	target := fetch.target
	data := fetch.buf
	m.live.copyFetch = nil
	return m.sendSourceToClipboard(target, data)
}

func sourceReplyMatches(fetch *copyFetch, result rpc.DocumentSourceResult, end int) bool {
	return result.ThreadID == fetch.target.threadID && result.ItemID == fetch.target.itemID &&
		result.Generation == fetch.target.generation && result.DialectRevision == fetch.target.dialect &&
		result.Span.Start == fetch.chunkStart && result.Span.End == end
}

func (m *model) sendSourceToClipboard(target copyTarget, data []byte) tea.Cmd {
	if target.what == copiedCode {
		switch {
		case bytes.HasSuffix(data, []byte("\r\n")):
			data = data[:len(data)-2]
		case bytes.HasSuffix(data, []byte("\n")):
			data = data[:len(data)-1]
		}
	}
	if len(data) > copyLimit {
		m.errorf("%s is %s; clipboard limit: 1 MiB; ask the agent to write it to a file", target.what, overLimitSize(len(data), copyLimit))
		return nil
	}
	m.noticef("sent %s to the terminal clipboard%s%s", target.what, m.iconSet().separator, pluralText(countClipboardLines(data), "line"))
	return tea.SetClipboard(string(data))
}

func countClipboardLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	lines := bytes.Count(data, []byte("\n"))
	if data[len(data)-1] != '\n' {
		lines++
	}
	return lines
}

func (m *model) copyTargetsFromDoc(doc *docState, source string) []copyTarget {
	blocks := slices.Concat(doc.blocks, doc.tail)
	if len(blocks) == 0 {
		return nil
	}
	dialect := cmp.Or(doc.dialect, marksani.DialectRevision)
	base := copyTarget{
		threadID: doc.threadID, itemID: doc.itemID, generation: doc.itemID, dialect: dialect,
	}
	separator := m.iconSet().separator
	targets := []copyTarget{}
	message := base
	message.what = copiedAnswer
	message.label = copyLabel("Answer", firstPlainLine(blocks), separator)
	message.spans = []rpc.DocumentSpan{{Start: messageSpanStart(blocks), End: messageSpanEnd(doc, blocks)}}
	message.lines = countClipboardLines([]byte(blocksPlainText(blocks)))
	if doc.final && source != "" {
		message.lines = countClipboardLines([]byte(source))
	}
	targets = append(targets, message)
	for _, block := range codeCopyBlocks(blocks) {
		if block.Kind != marksani.CodeBlock && block.Kind != marksani.Diagram {
			continue
		}
		text := runsPlainText(block.Runs)
		if text == "" {
			continue
		}
		target := base
		target.what = copiedCode
		head := "Code"
		if block.Language != "" {
			head += " " + singleLine(block.Language)
		}
		target.label = copyLabel(head, text, separator)
		target.spans = codeCopySpans(block)
		target.lines = countClipboardLines([]byte(text))
		targets = append(targets, target)
	}
	slices.Reverse(targets)
	return targets
}

func firstPlainLine(blocks []marksani.Block) string {
	for line := range strings.SplitSeq(blocksPlainText(blocks), "\n") {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

func messageSpanStart(blocks []marksani.Block) int {
	start := blocks[0].Span.Start
	for _, block := range blocks {
		start = min(start, block.Span.Start)
	}
	return start
}

func messageSpanEnd(doc *docState, blocks []marksani.Block) int {
	end := doc.through
	for _, block := range blocks {
		end = max(end, block.Span.End)
	}
	return end
}

func codeCopySpans(block marksani.Block) []rpc.DocumentSpan {
	var spans []rpc.DocumentSpan
	for _, run := range block.Runs {
		if len(run.Body) > 0 {
			for _, span := range run.Body {
				spans = append(spans, rpc.DocumentSpan{Start: span.Start, End: span.End})
			}
			continue
		}
		if run.Span.Start < run.Span.End {
			spans = append(spans, rpc.DocumentSpan{Start: run.Span.Start, End: run.Span.End})
		}
	}
	if len(spans) != 0 {
		return spans
	}
	return []rpc.DocumentSpan{{Start: block.Span.Start, End: block.Span.End}}
}

func codeCopyBlocks(blocks []marksani.Block) []marksani.Block {
	var out []marksani.Block
	var walk func([]marksani.Block)
	walk = func(children []marksani.Block) {
		for _, block := range children {
			if block.Kind == marksani.CodeBlock || block.Kind == marksani.Diagram {
				out = append(out, block)
			}
			walk(block.Children)
		}
	}
	walk(blocks)
	return out
}

func copyLabel(head, text, separator string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if !textinput.Blank(line) {
			return head + separator + singleLine(line)
		}
	}
	return head
}
