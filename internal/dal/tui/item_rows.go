package tui

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

var anchorLine = regexp.MustCompile(`^\[.*\S(?:#[0-9A-F]{4}(?:[0-9A-F]{4})?|@r[0-9a-f]{32}\.[0-9a-z]+)\]$`)

func tailoredLines(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), anchorLine.MatchString)
}

func itemBody(item rpc.Item) []string {
	return visibleLines(append(textLines(item.Text), tailoredLines(textLines(item.Output))...))
}

func visibleLines(lines []string) []string {
	if slices.ContainsFunc(lines, func(line string) bool { return strings.TrimSpace(line) != "" }) {
		return lines
	}
	return nil
}

func expanded(level string) bool {
	return level == verbosityHigh || level == verbosityFull
}

func (m *model) commandRow(item rpc.Item, level string) row {
	r := row{mark: "$", label: "Shell", subject: targetText(item), state: item.Status, duration: durationText(item.DurationMs), diagnostic: commandDiagnostic(item)}
	if level == verbosityFull {
		command := textinput.ApprovalText(item.Command)
		r.detail = textLines(command)
		if item.Cwd != "" {
			r.detail = append(r.detail, textLines("Directory: "+textinput.ApprovalText(item.Cwd))...)
		}
		r.body, r.dimBody = itemBody(item), true
	}
	if item.ExitCode != nil {
		r.meta = fmt.Sprintf("exit %d", *item.ExitCode)
	}
	return r
}

func commandDiagnostic(item rpc.Item) string {
	state := uilanguage.Status(item.Status)
	if item.Spill == nil || state != uilanguage.Failed && state != uilanguage.Declined {
		return item.Diagnostic
	}
	for _, line := range slices.Backward(tailoredLines(textLines(item.Output))) {
		if text := strings.TrimSpace(line); text != "" && !strings.HasPrefix(text, "[output truncated: ") {
			return text
		}
	}
	return ""
}

func changeLabel(kind string) string {
	switch kind {
	case "add":
		return "Created"
	case "delete":
		return "Deleted"
	case "update":
		return "Edited"
	}
	return "Changed"
}

func (m *model) changeRow(change rpc.FileChange, state string) row {
	path := textinput.ApprovalText(change.Path)
	r := row{label: changeLabel(change.Kind), subject: firstLine(path), keep: keepName, state: state, detail: textLines(path)}
	if change.DiffOmitted {
		r.body = []string{m.dimText("diff omitted, larger than 1 MiB")}
		return r
	}
	r.additions, r.deletions, r.hasCounts = change.Additions, change.Deletions, true
	if change.ASTSummary != nil {
		r.body = m.astHeaderLines(*change.ASTSummary, false)
	}
	r.body = append(r.body, m.diffBody(change.Diff)...)
	return r
}

func (m *model) diffBody(diff string) []string {
	rows := parseDiff(diff)
	width := numberWidth(rows)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, m.diffRowText(r, width))
	}
	return out
}

func declinedEditTargets(raw jsontext.Value) []string {
	var args struct {
		Paths []string `json:"paths"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return nil
	}
	return args.Paths
}

func (m *model) declinedEdit(item rpc.Item) []string {
	summary, targets := m.fileSummary(item), declinedEditTargets(item.Arguments)
	reason := cmp.Or(item.Output, item.Text)
	if len(targets) < 2 {
		summary.detail = textLines(textinput.ApprovalText(strings.Join(targets, "")))
		summary.body, targets = textLines(reason), nil
	}
	if reason != "" {
		reason = ": " + reason
	}
	out := m.renderRow(summary)
	for _, target := range targets {
		out = append(out, m.stateRows("Declined", textLines(textinput.ApprovalText(target)+reason))...)
		out = append(out, "")
	}
	return out
}

func (m *model) renderFileChange(item rpc.Item, level string) []string {
	if level != verbosityFull {
		return m.renderRow(m.fileSummary(item))
	}
	if item.Status == rpc.StatusDeclined {
		return m.declinedEdit(item)
	}
	summary, files := m.fileSummary(item), item.Changes
	if len(files) == 1 {
		one := m.changeRow(files[0], item.Status)
		summary.detail, summary.body, files = one.detail, one.body, nil
	}
	out := m.renderRow(summary)
	for _, change := range files {
		out = append(out, m.renderRow(m.changeRow(change, item.Status))...)
	}
	return slices.Insert(out, len(out)-1, m.bodyRows(itemBody(item), true)...)
}

func toolLabel(tool string) string {
	tool = firstLine(textinput.ApprovalText(tool))
	if tool == "" {
		return "Tool"
	}
	_, size := utf8.DecodeRuneInString(tool)
	return strings.ToUpper(tool[:size]) + tool[size:]
}

const argumentsUnavailable = "Arguments unavailable"

func targetText(item rpc.Item) string {
	return firstLine(textinput.ApprovalText(item.Target))
}

func argumentsOmitted(item rpc.Item) bool {
	var args struct {
		Omitted string `json:"omitted"`
	}
	return json.Unmarshal(item.Arguments, &args) == nil && args.Omitted == argumentsUnavailable
}

func toolSubject(item rpc.Item) string {
	if argumentsOmitted(item) {
		return argumentsUnavailable
	}
	return targetText(item)
}

func (m *model) advisorCard(item rpc.Item) ([]string, bool) {
	var args struct {
		Advisor  string `json:"advisor"`
		Severity string `json:"severity"`
	}
	if !isAdvisorItem(item) || json.Unmarshal(item.Arguments, &args) != nil {
		return nil, false
	}
	return m.renderAdvisorCard(args.Advisor, args.Severity, item.Output), true
}

func (m *model) evalRow(item rpc.Item, level string) row {
	var args struct {
		Code    *string `json:"code"`
		Omitted string  `json:"omitted"`
	}
	r := row{label: "Eval", state: item.Status, duration: durationText(item.DurationMs)}
	r.output(item, itemBody(item), level)
	if json.Unmarshal(item.Arguments, &args) == nil {
		switch {
		case args.Omitted == argumentsUnavailable:
			r.subject = argumentsUnavailable
		case args.Code != nil && level == verbosityFull:
			code := textinput.ApprovalText(*args.Code)
			r.subject, r.detail = firstLine(code), textLines(code)
		case args.Code != nil:
			r.subject = pluralText(len(textLines(*args.Code)), "line") + " of code"
		}
	}
	return r
}

func (m *model) toolRow(item rpc.Item, level string) row {
	r := row{label: toolLabel(item.Tool), subject: toolSubject(item), keep: kindOfTarget(item), state: item.Status, duration: durationText(item.DurationMs)}
	body := itemBody(item)
	r.output(item, body, level)
	if level == verbosityFull {
		r.detail = argumentLines(item.Arguments)
		if m.screen.cells(r.label) > rowLabelCells {
			r.detail = append([]string{"tool " + item.Tool}, r.detail...)
		}
	}
	if item.Status == rpc.StatusCompleted && (item.Tool == readTool || len(body) != 0) && item.Spill == nil {
		r.meta = m.lineCountText(len(body))
	}
	return r
}

func argumentLines(raw jsontext.Value) []string {
	args := decodedArguments(raw)
	if len(args) == 1 {
		for _, value := range args {
			return textLines(argumentText(value))
		}
	}
	return keyedLines(args)
}

func decodedArguments(raw jsontext.Value) map[string]jsontext.Value {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := d.ReadToken()
	if err != nil || start.Kind() != jsontext.KindBeginObject {
		return nil
	}
	args := make(map[string]jsontext.Value)
	for d.PeekKind() != jsontext.KindEndObject {
		key, keyErr := d.ReadToken()
		if keyErr != nil {
			return nil
		}
		name := key.String()
		value, valueErr := d.ReadValue()
		if valueErr != nil {
			return nil
		}
		end := d.InputOffset()
		args[name] = raw[end-int64(len(value)) : end]
	}
	if _, err = d.ReadToken(); err != nil {
		return nil
	}
	if _, err = d.ReadToken(); !errors.Is(err, io.EOF) {
		return nil
	}
	return args
}

func keyedLines(args map[string]jsontext.Value) []string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(args)) {
		out = append(out, textLines(textinput.ApprovalText(key)+": "+argumentText(args[key]))...)
	}
	return out
}

func argumentText(value jsontext.Value) string {
	return textinput.ApprovalText(subagentData(value))
}

func (m *model) renderDynamic(item rpc.Item, level string) []string {
	if card, ok := m.advisorCard(item); ok {
		return card
	}
	if silentTodo(item) {
		return nil
	}
	return m.renderRow(m.callRow(item, level))
}

func (m *model) renderItem(item rpc.Item, level string) []string {
	raw := item.Text
	item = sanitizeItem(item)
	switch item.Type {
	case "userMessage":
		return m.renderPrompt(markKeywords(item.Text, sanitizedSpans(raw, item.Text, spansOf(item.Keywords)), m.screen.theme))
	case "agentMessage":
		if strings.TrimSpace(item.Text) == "" {
			return nil
		}
		if len(item.Text) > markdownFrameBytes {
			return append(strings.Split(item.Text, "\n"), "")
		}
		return append(textLines(m.renderMarkdown(item.Text)), "")
	case "commandExecution":
		return m.renderRow(m.commandRow(item, level))
	case "fileChange":
		return m.renderFileChange(item, level)
	case "dynamicToolCall":
		return m.renderDynamic(item, level)
	default:
		return m.renderOtherItem(item, level)
	}
}

const subagentTool = "task"

func (m *model) attachChild(id string) {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		item := &m.live.items[i]
		if item.Type == "dynamicToolCall" && item.Tool == subagentTool && item.Status == "inProgress" {
			item.children = append(item.children, id)
			m.refreshToolReview(item)
			return
		}
	}
}

func (m *model) renderSettled(item rpc.Item, children []string, level string) []string {
	if item.Type == "dynamicToolCall" && item.Tool == subagentTool {
		return m.renderRow(m.subagentRow(item, children, level))
	}
	return m.renderItem(item, level)
}

func (m *model) subagentRow(item rpc.Item, children []string, level string) row {
	r := row{label: "Subagent", subject: toolSubject(item), state: item.Status, duration: durationText(item.DurationMs)}
	r.output(item, subagentResult(item), level)
	if level == verbosityFull {
		r.detail = argumentLines(item.Arguments)
		separator := m.iconSet().separator
		for _, id := range children {
			id = textinput.DisplayLine(id)
			r.detail = append(r.detail, "child "+id+separator+"/resume "+id)
		}
	}
	return r
}

func subagentResult(item rpc.Item) []string {
	var result struct {
		Data  jsontext.Value `json:"data"`
		Error string         `json:"error"`
	}
	text := cmp.Or(item.Output, item.Text)
	if json.Unmarshal([]byte(text), &result) != nil {
		return itemBody(item)
	}
	if result.Error != "" {
		return tailoredLines(textLines("error: " + sanitizeText(result.Error)))
	}
	if len(result.Data) == 0 {
		return nil
	}
	return visibleLines(tailoredLines(textLines(argumentText(result.Data))))
}

func subagentData(data jsontext.Value) string {
	var text string
	if json.Unmarshal(data, &text) == nil {
		return text
	}
	return string(data)
}

func (m *model) renderOtherItem(item rpc.Item, level string) []string {
	switch item.Type {
	case "reasoning":
		if expanded(level) {
			return m.renderRow(row{label: "Thinking", body: textLines(item.Text), dimBody: true})
		}
		return m.thinkingLine(item.Text)
	case "mcpToolCall":
		return m.renderRow(m.mcpRow(item, level))
	case "contextCompaction":
		return m.renderRow(row{label: "Compacted context", body: textLines(item.Text), dimBody: true})
	}
	return m.renderRow(row{label: item.Type, state: item.Status, body: m.fallbackBody(item, level), dimBody: true})
}

func (m *model) fallbackBody(item rpc.Item, level string) []string {
	const head, tail = 3, 10
	lines := itemBody(item)
	if level == verbosityFull {
		return lines
	}
	if item.Status == rpc.StatusFailed {
		if extra := len(lines) - tail; extra >= 2 {
			icons := m.iconSet()
			lines = lines[extra-1:]
			lines[0] = m.subtleText(icons.ellipsis + " " + pluralText(extra, "earlier line") + icons.separator + m.foldedReviewKey())
		}
	} else if extra := len(lines) - head; level != verbosityHigh && extra >= 2 {
		icons := m.iconSet()
		lines[head] = m.dimText(icons.ellipsis + " " + pluralText(extra, "more line") + icons.separator + m.foldedReviewKey())
		lines = lines[:head+1]
	}
	return lines
}

func (m *model) mcpRow(item rpc.Item, level string) row {
	name := textinput.ApprovalText(item.Server + "/" + item.Tool)
	r := row{label: "Called", subject: firstLine(name), state: item.Status, duration: durationText(item.DurationMs)}
	r.output(item, itemBody(item), level)
	if argumentsOmitted(item) {
		r.subject += m.iconSet().separator + argumentsUnavailable
	}
	if level == verbosityFull {
		r.detail = append(textLines(name), keyedLines(decodedArguments(item.Arguments))...)
	}
	return r
}
