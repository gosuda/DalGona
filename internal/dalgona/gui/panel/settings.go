//go:build gui

package panel

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	keyApproval           = "approval"
	keySandboxMode        = "sandbox.mode"
	keySandboxRoots       = "sandbox.writable_roots"
	keySandboxNetwork     = "sandbox.network"
	keySandboxUnavailable = "sandbox.on_unavailable"
	keyToolMode           = "tool_mode"
	keyEditStyle          = "edit_style"
	keyShellEnv           = "shell_env"
	keyUsageReservePct    = "usage_reserve_pct"
	keyVerbosity          = "verbosity"
	keyTheme              = "theme"
	keyIcons              = "icons"
	keyStatusHide         = "statusHide"
	keyEditReview         = "editReview"
	keyMemoryEnabled      = "memory.enabled"
	keyLSPEnabled         = "lsp.enabled"
	keyNotifications      = "notifications"
	hiddenModel           = "model"
)

type settingKind uint8

const (
	kindEnum settingKind = iota
	kindRoots
	kindStatusHide
	kindBool
)

type settingSpec struct {
	key         string
	kind        settingKind
	numeric     bool
	legend      string
	description string
	problem     string
}

var settingWords = map[string]string{
	"ask": "Ask", "auto": "Auto",
	"allow": "Allow", "deny": "Deny",
	"adaptive": "Adaptive", "prompt-each": "Prompt each", "fail": "Fail",
	"normal": "Normal", "eval-first": "Eval first", "eval-only": "Eval only",
	"anchor": "Anchor", "magic": "Magic", "hashline": "Hashline",
	"snapshot": "Snapshot", "inherit": "Inherit",
	"low": "Low", "medium": "Medium", "high": "High",
	"auto-soft": "Auto soft", "day": "Day", "soft-day": "Soft day", "night": "Night", "soft-night": "Soft night",
	"unicode": "Unicode", "nerd": "Nerd",
	"effort": "Effort", "approval": "Approval", "sandbox": "Sandbox", "folder": "Folder", "queue": "Queue", "cost": "Cost",
	"context": "Context", "mark": "Product mark",
}

var settingSpecs = map[string]settingSpec{
	keyApproval:           {kind: kindEnum, legend: "Approval", problem: "Choose a policy for approvals."},
	keySandboxMode:        {kind: kindEnum, legend: "Sandbox mode", problem: "Choose a sandbox mode."},
	keySandboxRoots:       {kind: kindRoots, legend: "Additional writable roots"},
	keySandboxNetwork:     {kind: kindEnum, legend: "Sandbox network", problem: "Choose a sandbox network policy."},
	keySandboxUnavailable: {kind: kindEnum, legend: "When sandbox is unavailable", problem: "Choose how to handle an unavailable sandbox."},
	keyToolMode:           {kind: kindEnum, legend: "Tool mode", problem: "Choose a tool mode."},
	keyEditStyle:          {kind: kindEnum, legend: "Edit style", problem: "Choose an edit style."},
	keyShellEnv:           {kind: kindEnum, legend: "Shell environment", problem: "Choose a shell environment mode."},
	keyUsageReservePct:    {kind: kindEnum, numeric: true, legend: "Usage reserve (%)", problem: "Choose a usage reserve."},
	keyVerbosity:          {kind: kindEnum, legend: "Verbosity", problem: "Choose a level of detail."},
	keyTheme:              {kind: kindEnum, legend: "Theme", problem: "Choose a theme."},
	keyIcons:              {kind: kindEnum, legend: "Icons", problem: "Choose an icon style."},
	keyStatusHide:         {kind: kindStatusHide, legend: "Hidden status items"},
	keyEditReview:         {kind: kindBool, legend: "Review edits", description: "Sends each edit's masked diff to the decider model."},
	keyMemoryEnabled:      {kind: kindBool, legend: "Memory", description: "Remembers facts and preferences across threads."},
	keyLSPEnabled:         {kind: kindBool, legend: "LSP diagnostics", description: "Collects language server diagnostics for edited files."},
	keyNotifications:      {kind: kindBool, legend: "Notifications", description: "Controls alerts for this endpoint. Desktop permission is separate."},
}

type wireSetting struct {
	Key     string           `json:"key"`
	Value   jsontext.Value   `json:"value"`
	Options []jsontext.Value `json:"options"`
}

type settingsReply struct {
	Version  string        `json:"version"`
	Settings []wireSetting `json:"settings"`
}

type settingsDraft struct {
	enums         map[string]string
	writableRoots []string
	statusHide    []string
	bools         map[string]bool
}

type settingsPanel struct {
	notifications shell.Widget
	endpoint      client.EndpointID
	picker        endpointPicker
	read          pending
	loaded        bool
	readErr       string
	conflict      string
	version       string
	retry         form.Control
	order         []settingSpec
	options       map[string][]string
	saved         settingsDraft
	draft         settingsDraft
	enumChoices   map[string][]form.Control
	roots         form.Field
	hide          []form.Control
	bools         map[string]*form.Control
	links         [3]form.Control
	op            operation
}

func (p *settingsPanel) open(r shell.Route) {
	*p = settingsPanel{
		notifications: p.notifications,
		picker:        p.picker,
		endpoint:      r.Thread.Endpoint,
	}
}

func (p *settingsPanel) release(out *[]state.Intent) {
	p.read.release(out)
	p.op.call.release(out)
}

func (p *settingsPanel) textInputFocused(gtx layout.Context) bool {
	return p.roots.Focused(gtx)
}

func wordFor(value string) string {
	if w, ok := settingWords[value]; ok {
		return w
	}
	return value
}

func optionLabel(key, value string) string {
	var label string
	switch key {
	case keyApproval:
		label = messages.Approval(value)
	case keySandboxMode:
		label = messages.Sandbox(value)
	default:
		return wordFor(value)
	}
	if label == "Unknown" {
		return wordFor(value)
	}
	return label
}

type parsedSettings struct {
	draft   settingsDraft
	options map[string][]string
	order   []settingSpec
}

func parseSettings(reply settingsReply) parsedSettings {
	draft := settingsDraft{enums: map[string]string{}, bools: map[string]bool{}}
	options := map[string][]string{}
	order := make([]settingSpec, 0, len(reply.Settings))
	for _, s := range reply.Settings {
		spec, known := settingSpecs[s.Key]
		spec.key = s.Key
		if !known {
			spec.legend = textinput.Escaped(s.Key)
			spec.problem = messages.SettingsChooseValue(spec.legend)
			k := s.Value.Kind()
			spec.numeric = k == jsontext.KindNumber
			if k == jsontext.KindTrue || k == jsontext.KindFalse {
				spec.kind = kindBool
			}
		}
		order = append(order, spec)
		if spec.numeric {
			s.Options = slices.DeleteFunc(s.Options, func(v jsontext.Value) bool { return v.Kind() != jsontext.KindNumber })
		}
		parseSetting(s, spec.kind, &draft, options)
	}
	return parsedSettings{draft: draft, options: options, order: order}
}

func parseSetting(s wireSetting, kind settingKind, draft *settingsDraft, options map[string][]string) {
	switch kind {
	case kindEnum:
		draft.enums[s.Key] = settingOptionText(s.Key, s.Value)
		options[s.Key] = stringOptions(s.Key, s.Options)
	case kindRoots:
		_ = json.Unmarshal(s.Value, &draft.writableRoots)
	case kindStatusHide:
		var list []string
		_ = json.Unmarshal(s.Value, &list)
		draft.statusHide = slices.DeleteFunc(list, func(v string) bool { return v == hiddenModel })
		options[s.Key] = stringOptions(s.Key, s.Options)
	case kindBool:
		var flag bool
		_ = json.Unmarshal(s.Value, &flag)
		draft.bools[s.Key] = flag
	}
}

func settingOptionText(key string, raw jsontext.Value) string {
	if key == keyUsageReservePct {
		pct, err := strconv.Atoi(string(raw))
		if err != nil || pct < 0 || pct > 100 {
			return ""
		}
		return strconv.Itoa(pct)
	}
	if raw.Kind() == jsontext.KindNumber {
		return string(raw)
	}
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

func stringOptions(key string, raw []jsontext.Value) []string {
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		v := settingOptionText(key, r)
		if v != "" && (key != keyStatusHide || v != hiddenModel) {
			out = append(out, v)
		}
	}
	return out
}

func (d settingsDraft) clone() settingsDraft {
	return settingsDraft{
		enums:         maps.Clone(d.enums),
		writableRoots: slices.Clone(d.writableRoots),
		statusHide:    slices.Clone(d.statusHide),
		bools:         maps.Clone(d.bools),
	}
}

func (p *settingsPanel) settleRead(s *scene) {
	v, done := p.read.settle(s)
	if !done {
		return
	}
	reply, err := decodeCall[settingsReply](v)
	if err != nil {
		p.readErr = err.Error()
		return
	}
	if len(reply.Version) != 64 || strings.Trim(reply.Version, "0123456789abcdef") != "" {
		p.readErr = "Incompatible settings response: missing or invalid version."
		return
	}
	parsed := parseSettings(reply)
	draft := parsed.draft.clone()
	for _, spec := range parsed.order {
		key, kind := spec.key, spec.kind
		if _, changed := p.editFor(spec); changed {
			draft.keepEdit(key, kind, p.draft)
			continue
		}
		if key == keySandboxRoots {
			p.roots = settingInput(spec.legend, strings.Join(draft.writableRoots, ", "))
		}
	}
	p.saved, p.options, p.order = parsed.draft, parsed.options, parsed.order
	p.version, p.draft, p.loaded = reply.Version, draft, true
}

func settingInput(legend, text string) form.Field {
	f := form.Field{Label: legend, Policy: linePolicy}
	if text != "" {
		f.Set(text)
	}
	return f
}

func (d *settingsDraft) keepEdit(key string, kind settingKind, prior settingsDraft) {
	switch kind {
	case kindEnum:
		d.enums[key] = prior.enums[key]
	case kindRoots:
		d.writableRoots = prior.writableRoots
	case kindStatusHide:
		d.statusHide = prior.statusHide
	case kindBool:
		d.bools[key] = prior.bools[key]
	}
}

func (p *settingsPanel) problem() string {
	for _, spec := range p.order {
		key := spec.key
		if spec.kind != kindEnum {
			continue
		}
		value := p.draft.enums[key]
		if key == keyUsageReservePct && value != "" && value == p.saved.enums[key] {
			continue
		}
		if !slices.Contains(p.options[key], value) {
			return spec.problem
		}
	}
	return ""
}

func sameItems(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func splitRoots(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (p *settingsPanel) edits() []settingEdit {
	var out []settingEdit
	for _, spec := range p.order {
		if edit, changed := p.editFor(spec); changed {
			out = append(out, edit)
		}
	}
	return out
}

func scalarEdit[T comparable](key string, saved, draft T) (settingEdit, bool) {
	if draft == saved {
		return settingEdit{}, false
	}
	return replaceEdit(key, draft), true
}

func (p *settingsPanel) editFor(spec settingSpec) (settingEdit, bool) {
	key := spec.key
	switch spec.kind {
	case kindEnum:
		if spec.numeric && p.saved.enums[key] != p.draft.enums[key] {
			return replaceEdit(key, jsontext.Value(p.draft.enums[key])), true
		}
		return scalarEdit(key, p.saved.enums[key], p.draft.enums[key])
	case kindRoots:
		if !slices.Equal(p.draft.writableRoots, p.saved.writableRoots) {
			roots := append([]string{}, p.draft.writableRoots...)
			return replaceEdit(key, roots), true
		}
	case kindStatusHide:
		if !sameItems(p.draft.statusHide, p.saved.statusHide) {
			return replaceEdit(key, slices.Clone(p.draft.statusHide)), true
		}
	case kindBool:
		return scalarEdit(key, p.saved.bools[key], p.draft.bools[key])
	}
	return settingEdit{}, false
}

func (p *settingsPanel) save(s *scene) {
	if problem := p.problem(); problem != "" {
		p.op.err = problem
		return
	}
	edits := p.edits()
	if len(edits) == 0 {
		s.close()
		return
	}
	params := batchWrite{Edits: edits, ExpectedVersion: p.version}
	p.conflict = ""
	p.op.start(s, request{endpoint: p.endpoint, method: "config/batchWrite", params: params})
}

func (p *settingsPanel) chooseEnum(gtx layout.Context, key string) {
	controls := p.enumControls(key)
	for i, value := range p.options[key] {
		if controls[i].Clicked(gtx) {
			p.draft.enums[key], p.op.err = value, ""
		}
	}
}

func (p *settingsPanel) enumControls(key string) []form.Control {
	if p.enumChoices == nil {
		p.enumChoices = map[string][]form.Control{}
	}
	n := len(p.options[key])
	for len(p.enumChoices[key]) < n {
		p.enumChoices[key] = append(p.enumChoices[key], form.Control{})
	}
	p.enumChoices[key] = p.enumChoices[key][:n]
	for i := range p.enumChoices[key] {
		p.enumChoices[key][i].Disabled = p.op.call.running()
	}
	return p.enumChoices[key]
}

func (p *settingsPanel) hideControls() []form.Control {
	n := len(p.options[keyStatusHide])
	for len(p.hide) < n {
		p.hide = append(p.hide, form.Control{})
	}
	p.hide = p.hide[:n]
	for i := range p.hide {
		p.hide[i].Disabled = p.op.call.running()
	}
	return p.hide
}

func (p *settingsPanel) chooseStatusHide(gtx layout.Context) {
	items := p.options[keyStatusHide]
	controls := p.hideControls()
	for i := range min(len(controls), len(items)) {
		if controls[i].Clicked(gtx) {
			p.draft.statusHide, p.op.err = toggled(p.draft.statusHide, items[i]), ""
		}
	}
}

func (p *settingsPanel) choose(gtx layout.Context, s *scene) {
	for _, spec := range p.order {
		key := spec.key
		switch spec.kind {
		case kindEnum:
			p.chooseEnum(gtx, key)
		case kindRoots:
			if ev := p.roots.Update(gtx, s.frame.RequestDismiss); ev.Changed {
				p.draft.writableRoots, p.op.err = splitRoots(p.roots.Text()), ""
			}
		case kindStatusHide:
			p.chooseStatusHide(gtx)
		case kindBool:
			p.chooseBool(gtx, key)
		}
	}
	p.follow(gtx, s)
}

func (p *settingsPanel) chooseBool(gtx layout.Context, key string) {
	if c := p.boolCheck(key); c.Clicked(gtx) {
		p.draft.bools[key], p.op.err = !p.draft.bools[key], ""
	}
}

func (p *settingsPanel) boolCheck(key string) *form.Control {
	if p.bools == nil {
		p.bools = map[string]*form.Control{}
	}
	if p.bools[key] == nil {
		p.bools[key] = &form.Control{}
	}
	p.bools[key].Disabled = p.op.call.running()
	return p.bools[key]
}

func (p *settingsPanel) follow(gtx layout.Context, s *scene) {
	panels := [...]string{"remote", "mcp", "failures"}
	for i := range p.links {
		if p.links[i].Clicked(gtx) {
			s.env.Open(shell.Route{Panel: panels[i]})
		}
	}
}

func toggled(items []string, item string) []string {
	if at := slices.Index(items, item); at >= 0 {
		return slices.Delete(slices.Clone(items), at, at+1)
	}
	return append(slices.Clone(items), item)
}

func (p *settingsPanel) update(gtx layout.Context, s *scene) {
	p.endpoint = defaultEndpoint(s.env, p.endpoint)
	if id, changed := p.picker.update(gtx, s.env.View.Endpoints(), p.endpoint); changed && !p.op.call.running() {
		p.release(s.out)
		*p = settingsPanel{
			notifications: p.notifications,
			picker:        p.picker,
			endpoint:      id,
		}
	}
	p.load(gtx, s)
	if p.loaded && !p.op.call.running() {
		p.choose(gtx, s)
	}
	if p.op.run.Clicked(gtx) && p.loaded && !p.op.call.running() {
		p.save(s)
	}
	p.settleSave(s)
}

func (p *settingsPanel) settleSave(s *scene) {
	v, done := p.op.call.settle(s)
	if !done {
		return
	}
	if v.State == state.CallSucceeded {
		s.refreshAfterSave(v, p.endpoint)
		s.announce(platform.AnnounceCompletion, "Settings saved")
		s.close()
		return
	}
	if coded, ok := errors.AsType[*rpc.RPCError](v.Err); ok && coded.Code == rpc.CodeInvalidRequest {
		p.startRead(s)
		p.conflict = "Settings changed elsewhere. Review your edits and save again."
		s.announce(platform.AnnounceFailure, p.conflict)
		return
	}
	p.op.err = messages.SettingsWriteError(failure(v))
	s.announce(platform.AnnounceFailure, p.op.err)
}

func (p *settingsPanel) startRead(s *scene) {
	p.loaded, p.readErr = false, ""
	p.read.start(s, request{endpoint: p.endpoint, method: "dalgona/settings/read", params: struct{}{}})
}

func (p *settingsPanel) load(gtx layout.Context, s *scene) {
	if p.retry.Clicked(gtx) || !p.loaded && !p.read.running() && p.readErr == "" {
		p.startRead(s)
	}
	reading := p.read.running()
	p.settleRead(s)
	if reading && p.readErr != "" && gtx.Focused(p.links[0].Tag()) && !s.frame.steppedTo(p.links[0].Tag()) {
		s.frame.Focus(gtx, p.retry.Tag())
	}
}

func (p *settingsPanel) guardScrim() bool {
	return p.roots.Composing() ||
		!maps.Equal(p.saved.enums, p.draft.enums) ||
		!maps.Equal(p.saved.bools, p.draft.bools) ||
		!slices.Equal(p.saved.writableRoots, p.draft.writableRoots) ||
		!slices.Equal(p.saved.statusHide, p.draft.statusHide) && !sameItems(p.saved.statusHide, p.draft.statusHide)
}

func (p *settingsPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	p.update(gtx, s)
	for i := range p.picker.options {
		p.picker.options[i].Disabled = p.op.call.running()
	}
	content := p.picker.rows(s, "Endpoint", p.endpoint)
	if p.conflict != "" {
		content = append(content, s.alert(p.conflict))
	}
	content = append(content, p.body(s)...)
	if p.op.err != "" && compactSettings(gtx) && !p.op.call.unknown(s) && !p.op.call.running() {
		st := failureText(s.env.Theme.Palette())
		st.Size, st.Leading = theme.SizeSmall, theme.LeadingDescription
		content = append(content, func(gtx layout.Context) layout.Dimensions {
			return announced(gtx, s.env.Shaper, st, p.op.err)
		})
	} else {
		content = append(content, p.op.status(s, "Saving the settings")...)
	}
	content = append(content, p.linkRows(s)...)
	if p.notifications != nil {
		content = append(content, func(gtx layout.Context) layout.Dimensions { return p.notifications.Layout(gtx, s.env) })
	}
	p.op.run.Disabled = !p.loaded
	n, row := rows(content)
	reserve := 0
	if p.readErr != "" {
		reserve = recoveryReserve(gtx)
	}
	return s.show(gtx, Content{
		Title: titles["settings"], Context: EndpointContext(s.env.View, p.endpoint), Rows: n, Row: row, Dismiss: "Close", Reserve: reserve,
		guardScrim: p.guardScrim(),
		Actions:    []layout.Widget{p.op.button(s, "Save", "Saving", chrome.ButtonPoint)},
	})
}

func compactSettings(gtx layout.Context) bool {
	return gtx.Constraints.Max.Y < gtx.Sp(unit.Sp(theme.PanelCompactTextHeight))
}

func (p *settingsPanel) body(s *scene) []layout.Widget {
	switch {
	case p.readErr != "":
		return []layout.Widget{
			s.alert(messages.SettingsReadError(p.readErr)),
			func(gtx layout.Context) layout.Dimensions {
				return p.retry.Button(gtx, s.frame.Focusable, s.env, "Try again", chrome.ButtonSecondary)
			},
		}
	case !p.loaded:
		return []layout.Widget{s.note("Loading settings…")}
	}
	var out []layout.Widget
	featuresLegend := false
	policyNoted := false
	for _, spec := range p.order {
		key := spec.key
		if spec.kind == kindBool && !featuresLegend {
			out = append(out, s.legend("Features"))
			featuresLegend = true
		}
		out = append(out, p.settingRows(s, spec)...)
		if !policyNoted && p.threadPolicyChanged(key) {
			out = append(out, s.note("Open threads keep their existing approval and sandbox."))
			policyNoted = true
		}
	}
	return out
}

func (p *settingsPanel) threadPolicyChanged(key string) bool {
	switch key {
	case keyApproval, keySandboxMode, keySandboxNetwork, keySandboxUnavailable:
		return p.draft.enums[key] != p.saved.enums[key]
	case keySandboxRoots:
		return !slices.Equal(p.draft.writableRoots, p.saved.writableRoots)
	}
	return false
}

func (p *settingsPanel) settingRows(s *scene, spec settingSpec) []layout.Widget {
	switch spec.kind {
	case kindEnum:
		return p.enumRows(s, spec.key, spec.legend)
	case kindRoots:
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			p.roots.Label = spec.legend
			if p.op.call.running() {
				return p.roots.Layout(gtx.Disabled(), s.frame.Focusable, s.env)
			}
			return p.roots.Layout(gtx, s.frame.Focusable, s.env)
		}}
	case kindStatusHide:
		return p.hideRows(s)
	case kindBool:
		return p.featureRows(s, spec)
	}
	return nil
}

func (p *settingsPanel) featureRows(s *scene, spec settingSpec) []layout.Widget {
	check := p.boolCheck(spec.key)
	opt := form.Option{ID: platform.NodeID(access.Path("setting", spec.key)), Label: spec.legend, Selected: p.draft.bools[spec.key], Description: spec.description}
	row := func(gtx layout.Context) layout.Dimensions {
		return check.Check(gtx, s.frame.Focusable, s.env, opt)
	}
	if spec.description == "" {
		return []layout.Widget{row}
	}
	opt.Content = func(gtx layout.Context) layout.Dimensions {
		st := bodyText(s.env.Theme.Palette())
		if check.Disabled || !gtx.Enabled() {
			st.Color = s.env.Theme.Palette().Dim
		}
		return chrome.DrawText(gtx, s.env.Shaper, st, spec.legend)
	}
	inset := layout.Inset{Left: dpUnit(themeOptionIndent + theme.Space3)}
	return []layout.Widget{row, func(gtx layout.Context) layout.Dimensions {
		return inset.Layout(gtx, s.note(spec.description))
	}}
}

func (p *settingsPanel) enumRows(s *scene, key, legend string) []layout.Widget {
	controls := p.enumControls(key)
	values := p.options[key]
	options := make([]form.Option, len(values))
	for i, value := range values {
		options[i] = form.Option{ID: platform.NodeID(access.Path("setting", key, value)), Label: optionLabel(key, value), Selected: p.draft.enums[key] == value}
	}
	return []layout.Widget{
		s.legend(legend),
		func(gtx layout.Context) layout.Dimensions {
			return form.Segments(gtx, s.frame.Focusable, s.env, controls, options)
		},
	}
}

func (p *settingsPanel) hideRows(s *scene) []layout.Widget {
	controls := p.hideControls()
	items := p.options[keyStatusHide]
	var out []layout.Widget
	out = append(out, s.legend("Hidden status items"))
	for i, item := range items {
		o := form.Option{ID: platform.NodeID(access.Path("setting", keyStatusHide, item)), Label: wordFor(item), Selected: slices.Contains(p.draft.statusHide, item)}
		out = append(out, func(gtx layout.Context) layout.Dimensions { return controls[i].Check(gtx, s.frame.Focusable, s.env, o) })
	}
	return out
}

func (p *settingsPanel) linkRows(s *scene) []layout.Widget {
	for i := range p.links {
		p.links[i].Disabled = p.op.call.running()
	}
	labels := [...]string{"Endpoints", "MCP servers", "Failure reporting"}
	widgets := make([]layout.Widget, len(labels))
	for i, label := range labels {
		widgets[i] = func(gtx layout.Context) layout.Dimensions {
			return p.links[i].Button(gtx, s.frame.Focusable, s.env, label, chrome.ButtonSecondary)
		}
	}
	return []layout.Widget{
		s.legend("More settings"),
		func(gtx layout.Context) layout.Dimensions {
			inset := layout.UniformInset(gtx.Metric.PxToDp(chrome.FocusOutset(gtx)))
			return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return form.Flow(gtx, theme.Space2, widgets...)
			})
		},
	}
}
