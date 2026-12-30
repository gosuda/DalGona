package tui

import (
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (m *model) commitTool(key string, item rpc.Item, children []string) {
	summary := m.callRow(item, verbosityMedium)
	var full []string
	if !isAskItem(item) {
		full = m.withAttachments(item, m.renderSettled(item, children, verbosityFull))
	}
	if m.commitSummary(key, summary, full) && !isAskItem(item) {
		m.markToolEntry(key)
	}
}

func (m *model) commitSummary(key string, summary row, full []string) bool {
	head, _ := m.rowHead(summary, &summary.cuts)
	lines := []string{head, ""}
	if full == nil {
		full = lines
	}
	if !m.keepEntry(key, full) {
		return false
	}
	m.queueCommit(heldCommit{lines: lines, summary: &summary})
	return true
}

func (m *model) markToolEntry(key string) {
	if n := len(m.out.entries); n > 0 && m.out.entries[n-1].key == key {
		m.out.entries[n-1].toolCall = true
	}
}

func (m *model) callRow(item rpc.Item, level string) row {
	switch {
	case item.Type == rpc.KindCommand:
		return m.commandRow(item, level)
	case item.Type == rpc.KindFileChange:
		return m.fileSummary(item)
	case item.Type == rpc.KindMCP:
		return m.mcpRow(item, level)
	case isAskItem(item):
		return m.askRow(item)
	case item.Tool == evalTool:
		return m.evalRow(item, level)
	case item.Tool == subagentTool:
		return m.subagentRow(item, nil, level)
	default:
		return m.toolRow(item, level)
	}
}

func (m *model) rowSuffix(r row, room int) string {
	s := &m.screen
	meta := m.rowMeta(r)
	if meta != "" {
		meta = " " + s.pad(meta, rowMetaCells-1)
	}
	required := s.cells(r.subject) + s.cells(meta)
	if r.diagnostic != "" {
		required += s.cells(r.diagnostic) + s.cells(s.iconSet().separator)
	}
	if r.duration != "" && required+rowDurationCells <= room {
		return meta + s.padLeft(s.theme.paint(roleDim, r.duration), rowDurationCells)
	}
	if required > room && (!strings.HasPrefix(r.meta, "exit ") || r.meta == "exit 0") {
		return ""
	}
	if required > room {
		return " " + m.rowMeta(r)
	}
	return meta
}

type targetKind uint8

const (
	keepStart targetKind = iota
	keepName
)

const diagnosticCells = 8

var nameTools = map[string]bool{
	"read": true, "read_file": true, "write": true, "edit": true, "ls": true,
	"list": true, "list_dir": true, "glob": true, "find": true, "web_fetch": true,
}

func kindOfTarget(item rpc.Item) targetKind {
	if item.Target != "" && (item.Type == rpc.KindFileChange || item.Type == rpc.KindDynamic && nameTools[item.Tool]) {
		return keepName
	}
	return keepStart
}

func splitTarget(kind targetKind, target string) (head, name string) {
	if kind == keepStart {
		return target, ""
	}
	start := max(0, strings.LastIndexAny(strings.TrimRight(target, `/\`), `/\`))
	return target[:start], target[start:]
}

func (cuts *linkCuts) fitSubject(s *screenState, r row, room, offset int) string {
	full := s.expand(r.subject)
	prefix := full[:r.prefixLen]
	head, name := splitTarget(r.keep, full[r.prefixLen:])
	left := room - s.cells(prefix)
	if name == "" || left < len("...") || s.cells(full) <= room {
		return cuts.fit(s, r.subject, room, offset)
	}
	tail := "..." + name
	head = prefix + s.truncate(head, left-s.cells(tail), "")
	tail = s.fitSuffix(tail, room-s.cells(head))
	if cuts != nil {
		*cuts = append(*cuts, linkCut{at: offset + len(head), partial: true})
	}
	return head + tail
}

func (s *screenState) rowSubject(r row, room, offset int, cuts *linkCuts) (string, int) {
	if r.diagnostic == "" {
		return cuts.fitSubject(s, r, room, offset), room
	}
	if r.subject == "" || room < diagnosticCells {
		return cuts.fit(s, r.diagnostic, room, offset), 0
	}
	separator := s.iconSet().separator
	free := room - s.cells(separator)
	_, name := splitTarget(r.keep, r.subject[r.prefixLen:])
	share := min(s.cells(r.subject), max(free/2, free-s.cells(r.diagnostic), min(s.cells(r.subject[:r.prefixLen]+"..."+name), free-diagnosticCells)))
	subject := cuts.fitSubject(s, r, share, offset)
	subject = s.pad(subject, share)
	diagnostic := cuts.fit(s, r.diagnostic, free-share, offset+len(subject)+len(separator))
	return subject + separator + diagnostic, share
}

func (r *row) output(item rpc.Item, lines []string, level string) {
	r.diagnostic = item.Diagnostic
	if level == verbosityFull {
		r.body, r.dimBody = lines, true
	}
}

func (m *model) fileSummary(item rpc.Item) row {
	r := row{label: "Change", state: item.Status, duration: durationText(item.DurationMs), diagnostic: item.Diagnostic, keep: kindOfTarget(item)}
	if len(item.Changes) == 0 {
		return m.proposedChange(item, r)
	}
	r.label, r.subject = changeLabel(item.Changes[0].Kind), targetText(item)
	if len(item.Changes) > 1 {
		r.label = "Changed"
		r.subject, r.prefixLen = m.countedSubject(len(item.Changes), r.subject)
	}
	for _, change := range item.Changes {
		if change.DiffOmitted {
			r.meta = "diff omitted"
			return r
		}
		r.additions += change.Additions
		r.deletions += change.Deletions
	}
	r.hasCounts = true
	return r
}

func (m *model) proposedChange(item rpc.Item, r row) row {
	r.subject = targetText(item)
	if item.Status != rpc.StatusDeclined || r.subject == "" {
		return r
	}
	r.label = ""
	if count := len(declinedEditTargets(item.Arguments)); count > 1 {
		r.subject, r.prefixLen = m.countedSubject(count, r.subject)
	}
	return r
}

func (m *model) countedSubject(count int, target string) (string, int) {
	files := pluralText(count, "file")
	if target == "" {
		return files, 0
	}
	prefix := files + m.iconSet().separator
	return prefix + target, len(prefix)
}
