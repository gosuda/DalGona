//go:build gui

package gallery

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"image"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/management"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/preferences"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type parityFieldSpec struct {
	panel      string
	title      string
	field      string
	submit     string
	initial    string
	appendText string
	wantValue  string
	method     string
	busy       string
}

type parityRejectObs struct {
	faultOffset      int
	fieldHeight      int
	fieldAboveSubmit bool
	composerFocused  bool
	transcriptFocus  bool
	dispatched       int32
}

type paritySecretObs struct {
	digestChanged bool
	faultFound    bool
}

type paritySecretSpec struct {
	panel string
	label string
	field string
	reach string
}

func paritySpecs() []parityFieldSpec {
	return []parityFieldSpec{
		{panel: "btw", title: "Side question", field: "Side question", submit: "Ask", appendText: "What changes the sheen?", wantValue: "What changes the sheen?", method: rpc.MethodBtwAsk, busy: "Asking"},
		{panel: "rename", title: "Rename thread", field: "New title", submit: "Rename", initial: "Polish desktop chrome surfaces", appendText: " parity", wantValue: "Polish desktop chrome surfaces parity", method: rpc.MethodThreadNameSet, busy: "Renaming"},
	}
}

func parityMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func parityAssets(t *testing.T) guitest.Assets {
	t.Helper()
	assets, err := guitest.LoadAssets()
	parityMust(t, err)
	return assets
}

func parityHas(r *guitest.Rig, name string, role platform.Role) bool {
	return slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
		return n.Role == role && n.Name == name
	})
}

func parityNodeValue(r *guitest.Rig, label string, role platform.Role) (string, bool) {
	for _, n := range r.Access.Nodes {
		if n.Role == role && n.Name == label {
			return n.Value, true
		}
	}
	return "", false
}

func parityPending(method string, count *atomic.Int32, ack chan<- struct{}) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Handlers[method] = func(ctx context.Context, _ jsontext.Value) (any, error) {
			count.Add(1)
			if ack != nil {
				select {
				case ack <- struct{}{}:
				default:
				}
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil
	}
}

func parityNew(t *testing.T, assets guitest.Assets, panel, label string, setup func(*guitest.Fixture) error) *guitest.Rig {
	t.Helper()
	scene := guitest.Scene{Size: image.Pt(1280, 800), TextScale: 1, Theme: theme.Day, Panel: panel, Label: label, Setup: setup}
	rig, err := guitest.New(t, assets, scene)
	parityMust(t, err)
	return rig
}

func parityTabTo(t *testing.T, r *guitest.Rig, label string, role platform.Role) platform.SemanticNode {
	t.Helper()
	r.Access.Find(t, label, role)
	closeNode := r.Access.Find(t, "Close", platform.RoleButton)
	r.Access.Request(t, closeNode, platform.ActionFocus)
	parityMust(t, r.Advance(0))
	for range 96 {
		parityMust(t, r.Key(key.NameTab, 0))
		field := r.Access.Find(t, label, role)
		if r.Access.Tree.Snapshot().Focus() != field.ID {
			continue
		}
		if field.Disabled || field.Bounds.Empty() || !field.Bounds.In(image.Rectangle{Max: r.Size}) {
			t.Fatalf("Tab reached %q without an enabled in-window field: %+v", label, field)
		}
		return field
	}
	t.Fatalf("Tab did not reach %q", label)
	return platform.SemanticNode{}
}

func parityRuneRange(node platform.SemanticNode) key.Range {
	start := min(max(node.Selection.Start, 0), len(node.Value))
	end := min(max(node.Selection.End, 0), len(node.Value))
	if start > end {
		start, end = end, start
	}
	return key.Range{Start: utf8.RuneCountInString(node.Value[:start]), End: utf8.RuneCountInString(node.Value[:end])}
}

func parityEdit(t *testing.T, r *guitest.Rig, label string, role platform.Role, text string) {
	t.Helper()
	node := r.Access.Find(t, label, role)
	sel := parityRuneRange(node)
	caret := sel.Start + utf8.RuneCountInString(text)
	parityMust(t, r.Input(key.EditEvent{Text: text, Range: sel}, key.SelectionEvent{Start: caret, End: caret}))
}

func parityType(t *testing.T, r *guitest.Rig, spec parityFieldSpec) {
	t.Helper()
	parityEdit(t, r, spec.field, platform.RoleTextField, spec.appendText)
	parityMust(t, r.Until("typed field value", func() bool {
		value, ok := parityNodeValue(r, spec.field, platform.RoleTextField)
		return ok && value == spec.wantValue
	}))
}

func parityFaultFor(r *guitest.Rig, target platform.NodeID) (platform.SemanticNode, bool) {
	var fault platform.SemanticNode
	count := 0
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleError && n.Target == target {
			fault, count = n, count+1
		}
	}
	return fault, count == 1
}

func parityReject(t *testing.T, r *guitest.Rig, label string, role platform.Role) (platform.SemanticNode, platform.SemanticNode) {
	t.Helper()
	before := r.Access.Find(t, label, role)
	parityEdit(t, r, label, role, "\nsecond line")
	parityMust(t, r.Advance(0))
	field := r.Access.Find(t, label, role)
	if field.Value != before.Value || field.Selection != before.Selection {
		t.Fatalf("rejected edit changed %q from %q at %v to %q at %v", label, before.Value, before.Selection, field.Value, field.Selection)
	}
	if r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("rejected edit moved focus away from %q", label)
	}
	fault, ok := parityFaultFor(r, field.ID)
	if !ok {
		t.Fatalf("rejected edit on %q emitted %d associated errors", label, parityErrorCount(r, field.ID))
	}
	if fault.Name == "" || fault.Bounds.Empty() || !fault.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("error for %q has no usable name or bounds: %+v", label, fault)
	}
	if fault.Bounds.Min.Y < field.Bounds.Min.Y+max(1, field.Bounds.Dy()/2) {
		t.Fatalf("error %v does not sit below the start of %q at %v", fault.Bounds, label, field.Bounds)
	}
	return field, fault
}

func parityErrorCount(r *guitest.Rig, target platform.NodeID) int {
	count := 0
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleError && n.Target == target {
			count++
		}
	}
	return count
}

func parityDismissEscape(t *testing.T, r *guitest.Rig, title string, count *atomic.Int32) parityRejectObs {
	t.Helper()
	if count.Load() != 0 {
		t.Fatalf("%s dispatched %d times before dismissal", title, count.Load())
	}
	parityMust(t, r.Key(key.NameEscape, 0))
	parityMust(t, r.Until("panel dismissed by Escape", func() bool {
		return !parityHas(r, title, platform.RoleDialog) && r.HasLabel("Transcript")
	}))
	parityMust(t, r.Advance(0))
	parityMust(t, r.Advance(0))
	if parityHas(r, title, platform.RoleDialog) || count.Load() != 0 {
		t.Fatalf("%s Escape reopened the panel or dispatched %d times", title, count.Load())
	}
	obs := parityRejectObs{
		composerFocused: r.Router.Source().Focused(r.Composer.FocusTag()),
		transcriptFocus: r.Router.Source().Focused(r.Transcript.FocusTag()),
	}
	if !obs.composerFocused {
		t.Fatalf("%s dismissal did not return focus to the composer", title)
	}
	parityMust(t, r.Key(key.NameEscape, 0))
	parityMust(t, r.Advance(0))
	if parityHas(r, title, platform.RoleDialog) || count.Load() != 0 {
		t.Fatalf("%s second Escape dispatched %d times or reopened the panel", title, count.Load())
	}
	obs.dispatched = count.Load()
	return obs
}

func parityRunRejectDismiss(t *testing.T, assets guitest.Assets, spec parityFieldSpec) parityRejectObs {
	t.Helper()
	count := &atomic.Int32{}
	r := parityNew(t, assets, spec.panel, spec.title, parityPending(spec.method, count, nil))
	field := parityTabTo(t, r, spec.field, platform.RoleTextField)
	if field.Value != spec.initial {
		t.Fatalf("%s initial value %q, want %q", spec.panel, field.Value, spec.initial)
	}
	submit := r.Access.Find(t, spec.submit, platform.RoleButton)
	obs := parityRejectObs{fieldHeight: field.Bounds.Dy(), fieldAboveSubmit: field.Bounds.Max.Y <= submit.Bounds.Min.Y}
	if !obs.fieldAboveSubmit {
		t.Fatalf("%s field %v is not above its submit action %v", spec.panel, field.Bounds, submit.Bounds)
	}
	parityType(t, r, spec)
	submit = r.Access.Find(t, spec.submit, platform.RoleButton)
	if submit.Disabled {
		t.Fatalf("%s submit %q stayed disabled after a valid edit", spec.panel, spec.submit)
	}
	field, fault := parityReject(t, r, spec.field, platform.RoleTextField)
	obs.faultOffset = fault.Bounds.Min.Y - field.Bounds.Min.Y
	parityEdit(t, r, spec.field, platform.RoleTextField, "?")
	parityMust(t, r.Until("error cleared by a valid edit", func() bool {
		current := r.Access.Find(t, spec.field, platform.RoleTextField)
		_, found := parityFaultFor(r, current.ID)
		return !found && current.Value == spec.wantValue+"?"
	}))
	dismissed := parityDismissEscape(t, r, spec.title, count)
	obs.composerFocused = dismissed.composerFocused
	obs.transcriptFocus = dismissed.transcriptFocus
	obs.dispatched = dismissed.dispatched
	return obs
}

func TestFormParityRejectedEditErrorAndDismissal(t *testing.T) {
	assets := parityAssets(t)
	obs := map[string]parityRejectObs{}
	for _, spec := range paritySpecs() {
		t.Run(spec.panel, func(t *testing.T) {
			obs[spec.panel] = parityRunRejectDismiss(t, assets, spec)
		})
	}
	panelObs, manageObs := obs["btw"], obs["rename"]
	diff := panelObs.faultOffset - manageObs.faultOffset
	if diff < 0 {
		diff = -diff
	}
	if diff > max(panelObs.fieldHeight, manageObs.fieldHeight) {
		t.Fatalf("error offset from field start differs by %dpx, fields %dpx and %dpx", diff, panelObs.fieldHeight, manageObs.fieldHeight)
	}
	if panelObs.composerFocused != manageObs.composerFocused || panelObs.transcriptFocus != manageObs.transcriptFocus {
		t.Fatalf("dismissal returned focus differently: panel composer=%t transcript=%t, manage composer=%t transcript=%t", panelObs.composerFocused, panelObs.transcriptFocus, manageObs.composerFocused, manageObs.transcriptFocus)
	}
	if panelObs.dispatched != 0 || manageObs.dispatched != 0 {
		t.Fatalf("dismissal dispatched panel=%d manage=%d", panelObs.dispatched, manageObs.dispatched)
	}
}

func parityBusyButton(r *guitest.Rig, before platform.SemanticNode, progress string) (platform.SemanticNode, bool) {
	for _, n := range r.Access.Nodes {
		if n.ID == before.ID && n.Name == before.Name && n.Description == progress && n.Role == platform.RoleButton && n.Disabled && !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: r.Size}) {
			return n, true
		}
	}
	return platform.SemanticNode{}, false
}

func parityDispatchAwaitBusy(t *testing.T, r *guitest.Rig, spec parityFieldSpec, count *atomic.Int32, ack <-chan struct{}) platform.SemanticNode {
	t.Helper()
	before := r.Access.Find(t, spec.submit, platform.RoleButton)
	if before.Disabled || before.Bounds.Empty() || !before.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("%s submit %q unavailable before dispatch: %+v", spec.panel, spec.submit, before)
	}
	parityMust(t, r.Key(key.NameReturn, 0))
	parityMust(t, r.Until("busy submit action", func() bool {
		_, found := parityBusyButton(r, before, spec.busy)
		return found
	}))
	select {
	case <-ack:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s first dispatch was not acknowledged", spec.panel)
	}
	if got := count.Load(); got != 1 {
		t.Fatalf("%s dispatched %d times, want one in-flight dispatch", spec.panel, got)
	}
	acknowledged, found := parityBusyButton(r, before, spec.busy)
	if !found {
		t.Fatalf("%s busy action was not preserved under %q/%v with progress %q after first dispatch", spec.panel, before.Name, before.ID, spec.busy)
	}
	return acknowledged
}

func parityRunBusy(t *testing.T, assets guitest.Assets, spec parityFieldSpec) {
	t.Helper()
	count := &atomic.Int32{}
	ack := make(chan struct{}, 1)
	t.Cleanup(func() {
		if got := count.Load(); got != 1 {
			t.Errorf("%s dispatched %d times through shutdown, want one", spec.panel, got)
		}
	})
	r := parityNew(t, assets, spec.panel, spec.title, parityPending(spec.method, count, ack))
	field := parityTabTo(t, r, spec.field, platform.RoleTextField)
	parityType(t, r, spec)
	busy := parityDispatchAwaitBusy(t, r, spec, count, ack)
	if value, ok := parityNodeValue(r, spec.field, platform.RoleTextField); !ok || value != spec.wantValue {
		t.Fatalf("%s busy field value %q, want %q", spec.panel, value, spec.wantValue)
	}
	at := f32.Pt(float32(busy.Bounds.Min.X+busy.Bounds.Max.X)/2, float32(busy.Bounds.Min.Y+busy.Bounds.Max.Y)/2)
	parityMust(t, r.Input(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at},
	))
	parityMust(t, r.Advance(0))
	if count.Load() != 1 {
		t.Fatalf("%s busy activation dispatched %d times, want one", spec.panel, count.Load())
	}
	if r.Access.Tree.Snapshot().Focus() == field.ID {
		parityMust(t, r.Key(key.NameReturn, 0))
		parityMust(t, r.Advance(0))
		if count.Load() != 1 {
			t.Fatalf("%s busy Return dispatched %d times, want one", spec.panel, count.Load())
		}
	} else if current := r.Access.Find(t, spec.field, platform.RoleTextField); !current.Disabled {
		t.Fatalf("%s busy field lost focus without being disabled: %+v", spec.panel, current)
	}
	if !parityHas(r, spec.title, platform.RoleDialog) {
		t.Fatalf("%s dialog %q missing while busy", spec.panel, spec.title)
	}
}

func TestFormParityBusySubmitDispatchesOnce(t *testing.T) {
	assets := parityAssets(t)
	for _, spec := range paritySpecs() {
		t.Run(spec.panel, func(t *testing.T) {
			parityRunBusy(t, assets, spec)
		})
	}
}

func parityFieldDigest(t *testing.T, r *guitest.Rig, bounds image.Rectangle) string {
	t.Helper()
	img, err := r.Capture()
	parityMust(t, err)
	if !bounds.In(img.Bounds()) {
		t.Fatalf("field bounds %v leave the captured frame %v", bounds, img.Bounds())
	}
	return frameDigest(img.SubImage(bounds).(*image.RGBA))
}

func parityNoSecret(t *testing.T, r *guitest.Rig, marker string) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		exposed := []string{n.Name, n.Description, n.Placeholder, n.Value, n.Reason, n.Action, string(n.ID), n.TextBefore}
		for _, text := range exposed {
			if strings.Contains(text, marker) {
				t.Fatalf("synthetic public marker exposed on role %d", n.Role)
			}
		}
	}
	for _, n := range r.Nodes {
		if strings.Contains(n.Desc.Label, marker) {
			t.Fatal("synthetic public marker exposed in the Gio node label")
		}
	}
	for _, n := range r.View.Notices() {
		if strings.Contains(n.Text, marker) {
			t.Fatal("synthetic public marker exposed in a notice")
		}
	}
}

func parityReachSecret(t *testing.T, r *guitest.Rig, spec paritySecretSpec) {
	t.Helper()
	if spec.reach == "provider" {
		radio := r.Access.Find(t, "OpenAI Logged in", platform.RoleRadioButton)
		r.Access.Request(t, radio, platform.ActionActivate)
		parityMust(t, r.Advance(0))
		parityMust(t, r.Until("secure API key field", func() bool {
			return parityHas(r, spec.field, platform.RoleSecureField)
		}))
		if !r.Access.Find(t, "OpenAI Logged in", platform.RoleRadioButton).Checked {
			t.Fatal("choosing the provider did not keep its radio checked")
		}
		return
	}
	parityMust(t, r.Wait("Connected with 0 tools."))
	parityMust(t, r.Click("Add user server"))
	parityMust(t, r.Until("secure variable value field", func() bool {
		return parityHas(r, spec.field, platform.RoleSecureField)
	}))
}

func parityRunSecret(t *testing.T, assets guitest.Assets, spec paritySecretSpec) paritySecretObs {
	t.Helper()
	const marker = "PUBLIC-MARKER-parity"
	r := parityNew(t, assets, spec.panel, spec.label, nil)
	parityReachSecret(t, r, spec)
	field := parityTabTo(t, r, spec.field, platform.RoleSecureField)
	before := parityFieldDigest(t, r, field.Bounds)
	parityEdit(t, r, spec.field, platform.RoleSecureField, marker)
	parityMust(t, r.Advance(0))
	typed := r.Access.Find(t, spec.field, platform.RoleSecureField)
	if typed.Value != "" || typed.Disabled {
		t.Fatalf("secure field exposed a value or lost availability: role=%d disabled=%t", typed.Role, typed.Disabled)
	}
	if r.Access.Tree.Snapshot().Focus() != typed.ID {
		t.Fatal("typing the secure value moved focus away from the field")
	}
	after := parityFieldDigest(t, r, field.Bounds)
	parityNoSecret(t, r, marker)
	_, fault := parityReject(t, r, spec.field, platform.RoleSecureField)
	parityNoSecret(t, r, marker)
	parityEdit(t, r, spec.field, platform.RoleSecureField, "x")
	parityMust(t, r.Until("secure field error cleared", func() bool {
		current := r.Access.Find(t, spec.field, platform.RoleSecureField)
		_, found := parityFaultFor(r, current.ID)
		return !found
	}))
	parityNoSecret(t, r, marker)
	return paritySecretObs{digestChanged: after != before, faultFound: fault.Target == typed.ID}
}

func TestFormParitySecureFieldKeepsSecretOutOfReports(t *testing.T) {
	assets := parityAssets(t)
	specs := []paritySecretSpec{
		{panel: "login", label: "Filter providers", field: "API key", reach: "provider"},
		{panel: "mcp", label: "MCP servers", field: "New variable value", reach: "add-server"},
	}
	obs := map[string]paritySecretObs{}
	for _, spec := range specs {
		t.Run(spec.panel, func(t *testing.T) {
			obs[spec.panel] = parityRunSecret(t, assets, spec)
		})
	}
	if !obs["login"].digestChanged || !obs["mcp"].digestChanged {
		t.Fatalf("masked typing changed no field pixels: %+v", obs)
	}
	if !obs["login"].faultFound || !obs["mcp"].faultFound {
		t.Fatalf("secure rejection was not targeted at its field: %+v", obs)
	}
}

func parityCaseByName(t *testing.T, name string) cases.Case {
	t.Helper()
	for _, c := range slices.Concat(preferences.Cases(), management.Cases()) {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("gallery case %q is missing", name)
	return cases.Case{}
}

func parityCountWrites(setup func(*guitest.Fixture) error, method string, count *atomic.Int32) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		if setup != nil {
			if err := setup(f); err != nil {
				return err
			}
		}
		next := f.Handlers[method]
		if next == nil {
			return fmt.Errorf("setup did not install the %s handler", method)
		}
		f.Handlers[method] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			count.Add(1)
			return next(ctx, raw)
		}
		return nil
	}
}

func parityConflictRig(t *testing.T, assets guitest.Assets, name, method string) (*guitest.Rig, *atomic.Int32) {
	t.Helper()
	c := parityCaseByName(t, name)
	if c.Exercise == nil {
		t.Fatalf("gallery case %q has no exercise", name)
	}
	count := &atomic.Int32{}
	scene := c.Scene
	scene.Size, scene.TextScale, scene.Theme = image.Pt(1280, 800), 1, theme.Day
	scene.Setup = parityCountWrites(c.Scene.Setup, method, count)
	rig, err := guitest.New(t, assets, scene)
	parityMust(t, err)
	c.Exercise(t, rig)
	return rig, count
}

func parityTextCandidate(label, fragment string, bounds image.Rectangle, window image.Point) (image.Rectangle, int, bool) {
	if strings.HasPrefix(label, "Errors: ") || strings.HasPrefix(label, "Status: ") {
		return image.Rectangle{}, 0, false
	}
	match := 1
	if strings.HasPrefix(label, fragment) {
		match = 0
	} else if !strings.Contains(label, fragment) {
		return image.Rectangle{}, 0, false
	}
	candidate := bounds.Intersect(image.Rectangle{Max: window})
	if candidate.Empty() || candidate.Dy() <= 1 {
		return image.Rectangle{}, 0, false
	}
	return candidate, match, true
}

func parityTextBounds(r *guitest.Rig, fragment string) image.Rectangle {
	var bounds image.Rectangle
	bestArea, tier := 0, -1
	for _, n := range r.Nodes {
		candidate, match, ok := parityTextCandidate(n.Desc.Label, fragment, n.Desc.Bounds, r.Size)
		if !ok {
			continue
		}
		area := candidate.Dx() * candidate.Dy()
		if tier == -1 || match < tier || match == tier && area < bestArea {
			bounds, bestArea, tier = candidate, area, match
		}
	}
	return bounds
}

func parityCheckSettingsConflict(t *testing.T, r *guitest.Rig, count *atomic.Int32) bool {
	t.Helper()
	parityMust(t, r.Wait("Settings changed elsewhere"))
	auto := r.Access.Find(t, "Auto", platform.RoleRadioButton)
	if !auto.Checked {
		t.Fatal("settings conflict discarded the local approval choice")
	}
	conflict := parityTextBounds(r, "Settings changed elsewhere")
	if conflict.Empty() || conflict.Max.Y > auto.Bounds.Min.Y {
		t.Fatalf("settings conflict %v is not above the retained choice %v", conflict, auto.Bounds)
	}
	save := r.Access.Find(t, "Save", platform.RoleButton)
	if save.Disabled || save.Bounds.Min.Y < auto.Bounds.Max.Y {
		t.Fatalf("settings save after conflict is unavailable or misplaced: %+v", save)
	}
	dialog := r.Access.Find(t, "Settings", platform.RoleDialog)
	if dialog.Bounds != (image.Rectangle{Max: r.Size}) {
		t.Fatalf("settings dialog bounds %v in %v", dialog.Bounds, r.Size)
	}
	parityMust(t, r.Advance(0))
	return count.Load() == 1
}

func parityCheckMCPConflict(t *testing.T, r *guitest.Rig, count *atomic.Int32) bool {
	t.Helper()
	parityMust(t, r.Wait("Your edits are kept below"))
	field := r.Access.Find(t, "Command", platform.RoleTextField)
	if field.Value != "workspace-index" {
		t.Fatalf("MCP conflict kept command %q, want the edited value", field.Value)
	}
	conflict := parityTextBounds(r, "Your edits are kept below")
	if conflict.Empty() || conflict.Max.Y > field.Bounds.Min.Y {
		t.Fatalf("MCP conflict %v is not above the retained field %v", conflict, field.Bounds)
	}
	reload := r.Access.Find(t, "Reload", platform.RoleButton)
	if reload.Disabled {
		t.Fatal("MCP conflict did not offer reload")
	}
	parityMust(t, r.Advance(0))
	return count.Load() == 1
}

func TestFormParityConflictRetainsEditsWithoutRedispatch(t *testing.T) {
	assets := parityAssets(t)
	settingsOnce, mcpOnce := false, false
	t.Run("settings", func(t *testing.T) {
		rig, count := parityConflictRig(t, assets, "settings/conflict/reload", "config/batchWrite")
		settingsOnce = parityCheckSettingsConflict(t, rig, count)
	})
	t.Run("mcp", func(t *testing.T) {
		rig, count := parityConflictRig(t, assets, "mcp/conflict/retain-edits", rpc.MethodMCPConfigWrite)
		mcpOnce = parityCheckMCPConflict(t, rig, count)
	})
	if !settingsOnce || !mcpOnce {
		t.Fatalf("conflict redispatch detected: settings once=%t, mcp once=%t", settingsOnce, mcpOnce)
	}
}
