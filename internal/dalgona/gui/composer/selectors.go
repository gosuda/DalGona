//go:build gui

package composer

import (
	"cmp"
	"image"
	"math"
	"slices"
	"strconv"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type selectorKind uint8

const (
	selectorNone selectorKind = iota
	selectorModel
	selectorEffort
	selectorApproval
	selectorSandbox
)

type settingEdit struct {
	KeyPath       string `json:"keyPath"`
	Value         any    `json:"value"`
	MergeStrategy string `json:"mergeStrategy"`
}

type settingBatch struct {
	Edits []settingEdit `json:"edits"`
}

type selectorOption struct {
	label          string
	detail         string
	value          string
	active         bool
	openModelPanel bool
}

type selectorTarget struct {
	thread state.ThreadKey
	kind   selectorKind
	draft  state.DraftKey
}

type quickSelectors struct {
	open     selectorKind
	pills    [4]form.Control
	opts     []form.Control
	shown    []selectorOption
	popup    popupList
	pending  map[selectorTarget]*state.SelectorWrite
	failures map[state.DraftKey]string
}

type selectorState struct {
	ep       state.EndpointView
	hasEp    bool
	model    string
	effort   string
	turn     *state.TurnEffort
	approval string
	sandbox  string
	efforts  []rpc.ReasoningEffortOption
	models   []rpc.Model
}

func (q *quickSelectors) close() { q.open, q.shown, q.opts = selectorNone, nil, nil }

func (q *quickSelectors) isOpen() bool { return q.open != selectorNone }

func readEscapeKey(gtx layout.Context) bool {
	pressed := false
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return pressed
		}
		if k, isKey := ev.(key.Event); isKey && k.State == key.Press {
			pressed = true
		}
	}
}

func (q *quickSelectors) settle(d *Dock) {
	for target, write := range q.pending {
		select {
		case err := <-write.Done:
			delete(q.pending, target)
			if err == nil {
				continue
			}
			if q.failures == nil {
				q.failures = make(map[state.DraftKey]string)
			}
			q.failures[write.Draft] = err.Error()
		default:
		}
	}
	if text, ok := q.failures[d.key]; ok {
		d.notice.fail(text)
		delete(q.failures, d.key)
	}
}

func (q *quickSelectors) update(gtx layout.Context, d *Dock, env frame) {
	q.settle(d)
	var st selectorState
	if env.Modal {
		q.close()
		gtx = gtx.Disabled()
	} else {
		st = readSelectorState(env)
	}
	q.pollPills(gtx, d, st)
	if q.open == selectorNone {
		return
	}
	if readEscapeKey(gtx) {
		q.close()
		return
	}
	options := selectorOptions(q.open, st)
	if !slices.Equal(q.shown, options) {
		q.replaceOptions(gtx, d, options)
		return
	}
	for i := range q.opts {
		if q.opts[i].Clicked(gtx) {
			q.applyOption(d, env, st, options[i])
			return
		}
	}
}

func (q *quickSelectors) pollPills(gtx layout.Context, d *Dock, st selectorState) {
	kinds := [4]selectorKind{selectorModel, selectorEffort, selectorApproval, selectorSandbox}
	shown := [4]bool{
		st.model != "" || len(st.models) > 0,
		len(st.efforts) >= 2,
		st.approval != "",
		st.sandbox != "",
	}
	for i, kind := range kinds {
		pill := &q.pills[i]
		pill.Disabled = !shown[i]
		if pill.Disabled {
			q.hidePill(gtx, d, kind, pill)
		}
		if !pill.Clicked(gtx) {
			continue
		}
		previous := q.open
		q.close()
		if previous != kind {
			q.popup.list.Position = layout.Position{}
			q.open = kind
		}
	}
}

func (q *quickSelectors) hidePill(gtx layout.Context, d *Dock, kind selectorKind, pill *form.Control) {
	focused := gtx.Focused(pill.Tag())
	if q.open == kind {
		for i := range q.opts {
			focused = focused || gtx.Focused(q.opts[i].Tag())
		}
		q.close()
	}
	if gtx.Enabled() && focused {
		gtx.Execute(focusEditor(d))
	}
}

func (q *quickSelectors) replaceOptions(gtx layout.Context, d *Dock, options []selectorOption) {
	var focused *selectorOption
	for i := range q.opts {
		if gtx.Focused(q.opts[i].Tag()) {
			focused = &q.shown[i]
			break
		}
	}
	q.shown = options
	q.opts = make([]form.Control, len(options))
	if focused == nil || !gtx.Enabled() {
		return
	}
	for i, option := range options {
		if option.openModelPanel == focused.openModelPanel && cmp.Or(option.value, option.label) == cmp.Or(focused.value, focused.label) {
			q.popup.bar.RevealListItem(&q.popup.list, i, len(options))
			gtx.Execute(key.FocusCmd{Tag: q.opts[i].Tag()})
			return
		}
	}
	q.close()
	gtx.Execute(focusEditor(d))
}

func (q *quickSelectors) applyOption(d *Dock, env frame, st selectorState, opt selectorOption) {
	kind := q.open
	q.close()
	if opt.openModelPanel {
		env.Open(shell.Route{Panel: "model", Thread: env.Thread})
		return
	}
	if kind == selectorSandbox {
		target := env.Thread
		if target.Endpoint == "" {
			target.Endpoint = st.ep.ID
		}
		env.Submit(state.SetThreadSandbox{Thread: target, Mode: opt.value})
		return
	}
	q.submitSetting(d, env, st, kind, opt.value)
}

func (q *quickSelectors) submitSetting(d *Dock, env frame, st selectorState, kind selectorKind, value string) {
	id := state.CallID("composer-setting-" + string(env.Window) + "-" + strconv.FormatUint(d.nextTicket(), 10))
	target := selectorTarget{thread: state.ThreadKey{Endpoint: st.ep.ID}, kind: kind, draft: draftKey(env)}
	write := &state.SelectorWrite{Draft: draftKey(env), Done: make(chan error, 1)}
	var call state.Call
	if kind == selectorEffort && env.Thread.Thread != "" {
		target.thread.Thread = env.Thread.Thread
		call = state.RoleSetCall(id, st.ep.ID, rpc.RoleSetParams{Scope: rpc.PresetScopeThread, ThreadID: env.Thread.Thread, Role: rpc.PresetRoleDefault, Effort: value})
	} else {
		edits := settingEdits(kind, st, value)
		write.Setting = edits[0].KeyPath
		call = state.Call{ID: id, Endpoint: st.ep.ID, Method: "config/batchWrite", Params: settingBatch{Edits: edits}}
	}
	if q.pending == nil {
		q.pending = make(map[selectorTarget]*state.SelectorWrite)
	}
	q.pending[target] = write
	call.Selector = write
	env.Submit(call)
}

func (q *quickSelectors) cycleMode(d *Dock, env frame) bool {
	st := readSelectorState(env)
	if !st.hasEp {
		return false
	}
	if len(st.efforts) >= 2 {
		idx := slices.IndexFunc(st.efforts, func(e rpc.ReasoningEffortOption) bool { return e.ReasoningEffort == st.effort })
		next := st.efforts[(idx+1)%len(st.efforts)].ReasoningEffort
		q.submitSetting(d, env, st, selectorEffort, next)
		if env.Announce != nil {
			env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: messages.ComposerThinkingEffortSet(next)})
		}
		return true
	}
	modes := [...]string{"ask", "auto", "yolo"}
	idx := slices.Index(modes[:], st.approval)
	next := modes[(idx+1)%len(modes)]
	q.submitSetting(d, env, st, selectorApproval, next)
	if env.Announce != nil {
		env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: messages.ComposerApprovalModeSet(messages.Approval(next))})
	}
	return true
}

func settingEdits(kind selectorKind, st selectorState, value string) []settingEdit {
	replace := func(path string, v any) settingEdit {
		return settingEdit{KeyPath: path, Value: v, MergeStrategy: "replace"}
	}
	switch kind {
	case selectorModel:
		edits := []settingEdit{replace("model", value)}
		if nextEffort := modelEffortFor(st.models, value, st.effort); nextEffort != "" {
			edits = append(edits, replace("model_reasoning_effort", nextEffort))
		}
		return edits
	case selectorEffort:
		return []settingEdit{replace("model_reasoning_effort", value)}
	case selectorApproval:
		return []settingEdit{replace("approval", value)}
	case selectorSandbox, selectorNone:
	}
	return nil
}

func modelEffortFor(models []rpc.Model, modelID, current string) string {
	idx := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == modelID || m.Model == modelID })
	if idx < 0 || len(models[idx].SupportedReasoningEfforts) == 0 {
		return ""
	}
	for _, e := range models[idx].SupportedReasoningEfforts {
		if e.ReasoningEffort == current {
			return current
		}
	}
	if models[idx].DefaultReasoningEffort != "" {
		return models[idx].DefaultReasoningEffort
	}
	return models[idx].SupportedReasoningEfforts[0].ReasoningEffort
}

func readSelectorState(env frame) selectorState {
	ep, ok := activeEndpoint(env)
	if !ok {
		return selectorState{}
	}
	tv, _ := threadOf(env)
	st := selectorState{ep: ep, hasEp: true, models: visibleModels(ep.Models), sandbox: ep.DraftSandbox}
	if tv != nil {
		st.model = cmp.Or(tv.Model, tv.Thread.Model)
		st.effort, st.approval, st.sandbox = tv.Effort, tv.Approval, tv.Sandbox
		st.turn = tv.TurnEffort
	}
	st.model = cmp.Or(st.model, ep.Config.Model)
	st.approval = normalizeApproval(cmp.Or(st.approval, ep.Approval, ep.Config.ApprovalPolicy))
	st.sandbox = normalizeSandbox(cmp.Or(st.sandbox, ep.Config.SandboxMode))
	if m, found := findModel(st.models, st.model); found {
		st.efforts = m.SupportedReasoningEfforts
		st.effort = cmp.Or(st.effort, ep.Config.ModelReasoningEffort, m.DefaultReasoningEffort)
	}
	return st
}

func activeEndpoint(env frame) (state.EndpointView, bool) {
	eps := env.view.Endpoints()
	for _, ep := range eps {
		if ep.ID == env.Thread.Endpoint {
			return ep, true
		}
	}
	if env.Thread.Endpoint == "" && len(eps) == 1 {
		return eps[0], true
	}
	return state.EndpointView{}, false
}

func visibleModels(all []rpc.Model) []rpc.Model {
	out := make([]rpc.Model, 0, len(all))
	for _, m := range all {
		if !m.Hidden {
			out = append(out, m)
		}
	}
	return out
}

func findModel(models []rpc.Model, id string) (rpc.Model, bool) {
	idx := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == id || m.Model == id })
	if idx < 0 {
		return rpc.Model{}, false
	}
	return models[idx], true
}

func normalizeApproval(v string) string {
	switch v {
	case "untrusted", "ask":
		return "ask"
	case "on-request", "on-failure", "auto":
		return "auto"
	case "never", "yolo":
		return "yolo"
	}
	return v
}

func normalizeSandbox(v string) string {
	switch v {
	case "danger-full-access", "dangerFullAccess", "off", "accept", "dangerously_accept", "dangerouslyAccept":
		return "off"
	case "workspace", "workspace-write", "workspaceWrite":
		return "workspace-write"
	case "read-only", "readOnly":
		return "read-only"
	}
	return v
}

func selectorOptions(kind selectorKind, st selectorState) []selectorOption {
	switch kind {
	case selectorModel:
		return modelSelectorOptions(st)
	case selectorEffort:
		return effortSelectorOptions(st)
	case selectorApproval:
		return approvalSelectorOptions(st.approval)
	case selectorSandbox:
		return sandboxSelectorOptions(st.sandbox)
	case selectorNone:
	}
	return nil
}

func modelSelectorOptions(st selectorState) []selectorOption {
	out := make([]selectorOption, 0, len(st.models)+1)
	for _, m := range st.models {
		out = append(out, selectorOption{
			label:  cmp.Or(m.DisplayName, m.ID),
			detail: m.Provider,
			value:  m.ID,
			active: m.ID == st.model || m.Model == st.model,
		})
	}
	out = append(out, selectorOption{label: "All models…", detail: "Open model picker", openModelPanel: true})
	return out
}

func effortSelectorOptions(st selectorState) []selectorOption {
	out := make([]selectorOption, 0, len(st.efforts))
	for _, e := range st.efforts {
		detail := e.Description
		if detail == e.ReasoningEffort {
			detail = ""
		}
		out = append(out, selectorOption{
			label:  e.ReasoningEffort,
			detail: detail,
			value:  e.ReasoningEffort,
			active: e.ReasoningEffort == st.effort,
		})
	}
	return out
}

func approvalSelectorOptions(current string) []selectorOption {
	return []selectorOption{
		{label: messages.Approval("ask"), detail: "Prompt before commands and edits", value: "ask", active: current == "ask"},
		{label: messages.Approval("auto"), detail: "Approve safe workspace actions", value: "auto", active: current == "auto"},
		{label: messages.Approval("yolo"), detail: "Run without approval prompts", value: "yolo", active: current == "yolo"},
	}
}

func sandboxSelectorOptions(current string) []selectorOption {
	return []selectorOption{
		{label: messages.Sandbox("read-only"), detail: "Allow reads only; block writes", value: "read-only", active: current == "read-only"},
		{label: messages.Sandbox("workspace-write"), detail: "Restrict writes to workspace", value: "workspace-write", active: current == "workspace-write"},
		{label: messages.Sandbox("off"), detail: "Turn off the local sandbox", value: "off", active: current == "off"},
	}
}

type pillSpec struct {
	kind         selectorKind
	idx          int
	shown        string
	semanticName string
	reserve      string
}

func (q *quickSelectors) widgets(env frame, look dockLook) []layout.Widget {
	st := readSelectorState(env)
	if !st.hasEp {
		return nil
	}
	out := q.selectorPills(st, env.Modal, look)
	if sb := st.ep.Capabilities.Sandbox; sb.Reported && sb.OuterSandbox {
		out = append(out, outerSandboxIndicator(sb.OuterSandboxReason, look))
	}
	return out
}

func (q *quickSelectors) selectorPills(st selectorState, modal bool, look dockLook) []layout.Widget {
	var out []layout.Widget
	if st.model != "" || len(st.models) > 0 {
		label := cmp.Or(st.model, "Model")
		out = append(out, q.pillWidget(pillSpec{selectorModel, 0, label, messages.ComposerSelectorModel(label), ""}, modal, look))
	}
	if len(st.efforts) >= 2 {
		shown, level := st.turn.Display(st.effort)
		spec := pillSpec{kind: selectorEffort, idx: 1, shown: shown, semanticName: messages.ComposerSelectorEffort(shown)}
		if shown == "" {
			spec.shown, spec.semanticName = "Effort", "Effort"
		}
		if shown != level {
			spec.reserve = "auto · medium"
		}
		out = append(out, q.pillWidget(spec, modal, look))
	}
	if st.approval != "" {
		shown := messages.Approval(st.approval)
		out = append(out, q.pillWidget(pillSpec{selectorApproval, 2, shown, messages.ComposerSelectorApproval(shown), ""}, modal, look))
	}
	if st.sandbox != "" {
		shown := messages.Sandbox(st.sandbox)
		out = append(out, q.pillWidget(pillSpec{selectorSandbox, 3, shown, messages.ComposerSelectorSandbox(shown), ""}, modal, look))
	}
	return out
}

func selectorHeight(gtx layout.Context, look dockLook, textHeight int) int {
	height := textHeight + 2*chrome.Dp(gtx, theme.Space1)
	if look.compact {
		height = min(height, chrome.Dp(gtx, theme.FieldActionHeight))
	}
	return max(chrome.Dp(gtx, theme.TagHeight), textHeight, height)
}

func outerSandboxIndicator(reason string, look dockLook) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		n := platform.SemanticNode{Role: platform.RoleStatus, Name: "Outer sandbox", Description: reason}
		n.Add(gtx.Ops)
		padX := chrome.Dp(gtx, theme.Space2)
		st := caption(look.palette.Dim)
		st.MaxLines = 1
		call, txt := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, st, "Outer sandbox")
		})
		size := image.Pt(txt.Size.X+2*padX, selectorHeight(gtx, look, txt.Size.Y))
		chrome.Place(gtx, image.Pt(padX, (size.Y-txt.Size.Y)/2), call)
		return layout.Dimensions{Size: size}
	}
}

func (q *quickSelectors) pillWidget(spec pillSpec, modal bool, look dockLook) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		open := !modal && q.open == spec.kind
		q.pills[spec.idx].Disabled = modal
		return q.drawPill(gtx, &q.pills[spec.idx], spec, open, look)
	}
}

func (spec pillSpec) recordLabel(gtx layout.Context, look dockLook, st chrome.TextStyle, suffix string) (op.CallOp, layout.Dimensions) {
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, look.shaper, st, spec.shown+suffix)
	})
	if spec.reserve != "" {
		_, reserve := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, st, spec.reserve+suffix)
		})
		dims.Size.X = max(dims.Size.X, reserve.Size.X)
	}
	return call, dims
}

func (q *quickSelectors) drawPill(gtx layout.Context, click *form.Control, spec pillSpec, open bool, look dockLook) layout.Dimensions {
	p := look.palette
	radius := chrome.Dp(gtx, theme.RadiusControl)
	return click.Custom(gtx, form.CustomFace{Ring: p.Text, Radius: radius, Node: platform.SemanticNode{Role: platform.RoleButton, Name: spec.semanticName, Expandable: true, Expanded: open, Action: "activate"}}, func(gtx layout.Context, hovered bool) layout.Dimensions {
		padX := chrome.Dp(gtx, theme.Space2)
		ink := p.Dim
		if open || hovered {
			ink = p.Text
		}
		st := caption(ink)
		st.Weight = theme.WeightControl
		st.MaxLines = 1
		gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
		measure := gtx
		measure.Constraints.Max.X = math.MaxInt
		call, txt := spec.recordLabel(measure, look, st, " ▾")
		if txt.Size.X > gtx.Constraints.Max.X {
			call, txt = spec.recordLabel(gtx, look, st, "")
		}
		size := image.Pt(txt.Size.X+2*padX, selectorHeight(gtx, look, txt.Size.Y))
		box := image.Rectangle{Max: size}
		switch {
		case open:
			chrome.FillRRect(gtx, p.Tone, box, radius)
			chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		case hovered:
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		chrome.Place(gtx, image.Pt(padX, (size.Y-txt.Size.Y)/2), call)
		return layout.Dimensions{Size: size}
	})
}

func (q *quickSelectors) popover(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	options := q.shown
	if len(options) == 0 {
		return layout.Dimensions{}
	}
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, chrome.Dp(gtx, theme.SelectorWidth))
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, chrome.Dp(gtx, theme.SelectorMaxHeight))
	return chrome.Card(gtx, look.theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
		return q.popup.layout(gtx, look, len(options), func(gtx layout.Context, i int) layout.Dimensions {
			opt := options[i]
			return q.opts[i].MenuItem(gtx, env.Env, form.Option{
				ID:    platform.NodeID(access.Path("quick-option", cmp.Or(opt.value, opt.label))),
				Label: opt.label, Description: opt.detail, Selected: opt.active,
				Content: func(gtx layout.Context) layout.Dimensions { return optionText(gtx, opt, look) },
			})
		})
	})
}

func optionText(gtx layout.Context, opt selectorOption, look dockLook) layout.Dimensions {
	lbl := small(look.palette.Text)
	if opt.active {
		lbl.Weight = theme.WeightStrong
	}
	lbl.MaxLines = 1
	det := caption(look.palette.Dim)
	det.MaxLines = 1
	return column(gtx, 0,
		func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, look.shaper, lbl, opt.label) },
		func(gtx layout.Context) layout.Dimensions {
			if opt.detail == "" {
				return layout.Dimensions{}
			}
			return chrome.PaintText(gtx, look.shaper, det, opt.detail)
		},
	)
}
