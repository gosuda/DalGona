//go:build gui

package workspace

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"image"
	"strings"
	"sync/atomic"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type screen struct {
	component           int
	route, title, first string
}

func Cases() []cases.Case {
	files := screen{48, "files", "Files", "Open workspace"}
	terminal := screen{49, "terminal", "Terminal", "Start terminal"}
	doctor := screen{50, "doctor", "Diagnostics", "Run local checks"}
	failures := screen{51, "failures", "Failures and reporting", "Reload"}
	bug := screen{51, "bug", "Report a bug", "Create masked bundle"}
	retryFolder := failFirst(rpc.MethodWorkspaceList, fileTree)
	retryTerminals := failFirst(rpc.MethodTerminalList, terminals)
	retryDiagnostics := failFirst(rpc.MethodDiagnosticsRun, localDiagnostics)
	retryRecords := failFirst(rpc.MethodFailuresList, noRecords)
	retryBundle := failFirst(rpc.MethodBugBundle, bundle)
	return []cases.Case{
		files.show("closed", "inspect", nil, accessPrompt),
		files.show("unavailable", "upgrade", without(rpc.FeatureWorkspace), blockedFiles),
		files.show("loading", "request-access", pending(rpc.MethodWorkspaceOpen), openingFiles),
		files.show("denied", "request-access", denyFirst, deniedFiles),
		files.show("denied", "retry", denyFirst, retryFiles),
		files.show("failed", "list", retryFolder, failedFolder),
		files.show("failed", "refresh", retryFolder, refreshFolder),
		files.show("tree", "open", fileTree, browse),
		files.show("empty", "enter-folder", fileTree, emptyFolder),
		files.show("filtered-empty", "search", fileTree, noMatch),
		files.show("editable", "select", fileTree, editable),
		files.show("view-only", "select", fileTree, viewOnly),
		files.show("dirty", "edit", fileTree, dirty),
		files.show("dirty", "switch-tab", fileTree, leaveGuard),
		files.show("dirty", "keep-editing", fileTree, keepEditing),
		files.show("stale", "watch", fileTree, stale),
		files.show("conflict", "save", fileTree, conflict),
		files.show("resolved", "use-theirs", fileTree, resolve),
		terminal.show("ready", "inspect", nil, prelaunch),
		terminal.offlineTerminal(),
		terminal.show("blocked", "upgrade", without(rpc.FeatureTerminal), blockedTerminal),
		terminal.show("denied", "browse", denyFirst, deniedTerminal),
		terminal.loadingList(),
		terminal.show("empty", "browse", noTerminals, emptyList),
		terminal.show("running", "browse", terminals, running),
		terminal.show("failed", "browse", retryTerminals, failedList),
		terminal.show("failed", "retry", retryTerminals, retryList),
		doctor.show("ready", "inspect", nil, checks),
		doctor.show("unavailable", "upgrade", without(rpc.FeatureDiagnostics), blockedChecks),
		doctor.show("running", "local", pending(rpc.MethodDiagnosticsRun), checking),
		doctor.show("cancelled", "stop", pending(rpc.MethodDiagnosticsRun), stopChecks),
		doctor.show("failed", "local", retryDiagnostics, failedChecks),
		doctor.show("failed", "retry", retryDiagnostics, retryChecks),
		doctor.show("online", "results", onlineDiagnostics, onlineChecks),
		doctor.show("offline", "local", nil, offlineChecks),
		failures.show("ready", "inspect", nil, records),
		failures.show("loading", "open", pending(rpc.MethodFailuresList), loadingRecords),
		failures.show("empty", "open", noRecords, emptyRecords),
		failures.show("failed", "open", retryRecords, failedRecords),
		failures.show("failed", "retry", retryRecords, reloadRecords),
		failures.show("unavailable", "upgrade", without(rpc.FeatureReporting, rpc.FeatureFailureRecords), blockedRecords),
		failures.show("content-free", "read", masked, readRecord),
		failures.show("masked", "read", excerpt, readExcerpt),
		failures.show("removed", "read", removed, gone),
		failures.show("restricted", "reporting", restricted, reporting),
		bug.show("ready", "inspect", nil, noConsent),
		bug.show("loading", "create-local", pending(rpc.MethodBugBundle), creating),
		bug.show("failed", "create-local", retryBundle, bundleFailed),
		bug.show("failed", "retry", retryBundle, retryPreview),
		bug.show("preview", "create-local", bundle, preview),
		{Component: 51, Route: "bug", State: "preview", Step: "cancel", Scene: guitest.Scene{Panel: bug.route, Label: bug.first, Setup: bundle}, Exercise: cancelPreview},
	}
}

func (s screen) show(state, step string, setup func(*guitest.Fixture) error, drive func(*testing.T, *guitest.Rig) platform.SemanticNode) cases.Case {
	return cases.Case{
		Component: s.component, Route: s.route, State: state, Step: step,
		Scene: guitest.Scene{Panel: s.route, Label: s.first, Setup: setup},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			require(t, r.Advance(0))
			target := drive(t, r)
			n := alignClipped(t, r, reveal(t, r, target.Name, target.Role))
			assertPreserved(t, s.route, target, n)
			require(t, r.Advance(0))
			require(t, r.Advance(0))
			s.assertSurface(t, r)
			s.assertTarget(t, r, target)
		},
	}
}

func (s screen) assertSurface(t *testing.T, r *guitest.Rig) {
	t.Helper()
	if thread := r.Shell.Open(); thread.Endpoint != guitest.EndpointID || thread.Thread != guitest.ThreadID {
		t.Fatalf("%s changed the active thread to %v", s.route, thread)
	}
	switch s.route {
	case "files", "terminal":
		if r.Shell.DrawerTab() != s.route {
			t.Fatalf("drawer switched to %q, want %q", r.Shell.DrawerTab(), s.route)
		}
		if r.Size.X >= int(theme.DrawerDockWidth) {
			if !button(t, r, s.title, enabled).Selected || !r.HasLabel("Inspection drawer") {
				t.Fatalf("%s is not the selected drawer tab", s.title)
			}
			return
		}
	}
	if dialog := r.Access.Find(t, s.title, platform.RoleDialog); dialog.Bounds.Empty() {
		t.Fatalf("%s dialog has no bounds", s.title)
	}
}

func withinWorkspaceWindow(bounds image.Rectangle, size image.Point) bool {
	return !bounds.Empty() && bounds.In(image.Rectangle{Max: size})
}

func (s screen) assertTarget(t *testing.T, r *guitest.Rig, target platform.SemanticNode) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Name != target.Name || n.Role != target.Role {
			continue
		}
		assertPreserved(t, s.route, target, n)
		if targetExposed(t, r, n) {
			return
		}
	}
	t.Fatalf("%s: %q not fully exposed in %v, text scale %g", s.route, target.Name, r.Size, r.Metric.PxPerSp)
}

func assertPreserved(t *testing.T, route string, want, got platform.SemanticNode) {
	t.Helper()
	if got.Disabled != want.Disabled || got.Selected != want.Selected || got.Value != want.Value || got.Action != want.Action {
		t.Fatalf("%s changed during reveal: %+v -> %+v", route, want, got)
	}
}

func targetExposed(t *testing.T, r *guitest.Rig, n platform.SemanticNode) bool {
	t.Helper()
	if !withinWorkspaceWindow(n.Bounds, r.Size) {
		return false
	}
	raw, ok := outerRawBounds(r, n)
	if !ok {
		return false
	}
	if raw == n.Bounds {
		return true
	}
	if fixedControl(r, n.Name, raw) {
		return false
	}
	area := viewport(t, r)
	return raw.Dy() > area.Dy() && raw.Min.Y == area.Min.Y && n.Bounds == raw.Intersect(area)
}

func outerRawBounds(r *guitest.Rig, n platform.SemanticNode) (image.Rectangle, bool) {
	var outer image.Rectangle
	for _, node := range r.Nodes {
		b := node.Desc.Bounds
		if node.Desc.Label == n.Name && n.Bounds.In(b) && b.Dx()*b.Dy() > outer.Dx()*outer.Dy() {
			outer = b
		}
	}
	if !outer.Empty() {
		return outer, true
	}
	return image.Rectangle{}, false
}

func alignClipped(t *testing.T, r *guitest.Rig, n platform.SemanticNode) platform.SemanticNode {
	t.Helper()
	raw, ok := outerRawBounds(r, n)
	if !ok || raw == n.Bounds || fixedControl(r, n.Name, raw) {
		return n
	}
	area := viewport(t, r)
	if !raw.Overlaps(area) {
		return n
	}
	if dy := raw.Min.Y - area.Min.Y; dy != 0 {
		wheel(t, r, area, dy)
		return r.Access.Find(t, n.Name, n.Role)
	}
	return n
}

func (s screen) offlineTerminal() cases.Case {
	return cases.Case{
		Component: s.component, Route: s.route, State: "offline", Step: "disconnect",
		Scene: guitest.Scene{Panel: s.route, Label: s.first},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			button(t, r, s.first, enabled)
			require(t, r.Fixture.Disconnect(guitest.EndpointID))
			require(t, r.Until("terminal start disabled after disconnect", func() bool {
				n, ok := r.Button(s.first)
				return ok && n.Desc.Disabled
			}))
			s.assertSurface(t, r)
			button(t, r, s.first, disabled)
			button(t, r, browseTerminals, disabled)
		},
	}
}

func (s screen) loadingList() cases.Case {
	var requests atomic.Int32
	setup := func(f *guitest.Fixture) error {
		requests.Store(0)
		f.Handlers[rpc.MethodTerminalList] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			var req rpc.TerminalListParams
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if req.WorkspaceID != workspaceID {
				return nil, fmt.Errorf("unexpected terminal workspace %q", req.WorkspaceID)
			}
			requests.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil
	}
	sc := s.show("loading", "browse", setup, listing)
	exercise := sc.Exercise
	sc.Exercise = func(t *testing.T, r *guitest.Rig) {
		exercise(t, r)
		require(t, r.Until("initial terminal list request", func() bool { return requests.Load() > 0 }))
		refresh := button(t, r, refreshList, disabled)
		r.Access.Request(t, refresh, platform.ActionActivate)
		require(t, r.Advance(0))
		center := refresh.Bounds.Min.Add(refresh.Bounds.Size().Div(2))
		at := f32.Pt(float32(center.X), float32(center.Y))
		require(t, r.Input(
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at},
		))
		require(t, r.Advance(0))
		button(t, r, refreshList, disabled)
		button(t, r, s.first, enabled)
		if r.HasLabel(browseTerminals) || requests.Load() != 1 {
			t.Fatalf("lost terminal grant or repeated list request: browse=%t, requests=%d", r.HasLabel(browseTerminals), requests.Load())
		}
		s.assertSurface(t, r)
	}
	return sc
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type availability bool

const (
	enabled  availability = false
	disabled availability = true
)

func workspacePanelBounds(r *guitest.Rig) image.Rectangle {
	panel := image.Rectangle{Max: r.Size}
	if closeButton, ok := r.Button("Close"); ok {
		panel.Max.Y = closeButton.Desc.Bounds.Min.Y
		return panel
	}
	for _, node := range r.Nodes {
		if node.Desc.Label == "Inspection drawer" {
			return node.Desc.Bounds
		}
	}
	return panel
}

func viewport(t *testing.T, r *guitest.Rig) image.Rectangle {
	t.Helper()
	panel := workspacePanelBounds(r)
	var area image.Rectangle
	for _, n := range r.Nodes {
		b := n.Desc.Bounds
		if n.Desc.Gestures&input.ScrollGesture != 0 && b.Min.Y > 0 && b.In(panel) && b.Dx()*b.Dy() > area.Dx()*area.Dy() {
			area = b
		}
	}
	if area.Empty() {
		t.Fatalf("missing panel scroll area at %v", r.Size)
	}
	return area
}

func wheel(t *testing.T, r *guitest.Rig, area image.Rectangle, dy int) {
	t.Helper()
	p := area.Min.Add(area.Size().Div(2))
	require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y)), Scroll: f32.Pt(0, float32(dy))}))
	require(t, r.Advance(0))
}

func seek(t *testing.T, r *guitest.Rig, label string, match func(image.Rectangle) bool) {
	t.Helper()
	area := viewport(t, r)
	if match(area) {
		return
	}
	wheel(t, r, area, -r.Size.Y*16)
	for range 80 {
		area = viewport(t, r)
		if match(area) {
			return
		}
		wheel(t, r, area, max(1, area.Dy()*3/4))
	}
	t.Fatalf("cannot reveal %q in %v at %v", label, area, r.Size)
}

func fixedControl(r *guitest.Rig, name string, b image.Rectangle) bool {
	if !withinWorkspaceWindow(b, r.Size) {
		return false
	}
	closeButton, modal := r.Button("Close")
	parent := closeButton.ParentID
	for _, n := range r.Nodes {
		if !modal && n.Desc.Label == "Inspection drawer" {
			parent = n.ID
		}
		if n.Desc.Label == name && n.Desc.Bounds == b && n.ParentID == parent {
			return true
		}
	}
	return false
}

func observe(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	for _, label := range labels {
		seek(t, r, label, func(area image.Rectangle) bool {
			for _, n := range r.Nodes {
				d := n.Desc
				if strings.Contains(d.Label, label) && (d.Bounds.Overlaps(area) || fixedControl(r, d.Label, d.Bounds)) {
					return true
				}
			}
			return false
		})
		require(t, r.Wait(label))
	}
}

func reveal(t *testing.T, r *guitest.Rig, name string, role platform.Role) platform.SemanticNode {
	t.Helper()
	seek(t, r, name, func(area image.Rectangle) bool {
		for _, n := range r.Access.Nodes {
			if n.Name != name || n.Role != role || n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
				continue
			}
			return n.Bounds.Min.Add(n.Bounds.Size().Div(2)).In(area) || fixedControl(r, name, n.Bounds)
		}
		return false
	})
	return r.Access.Find(t, name, role)
}

func click(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	n := button(t, r, name, enabled)
	raw, ok := r.Button(name)
	if !ok || raw.Desc.Disabled {
		t.Fatalf("missing enabled pointer target %q", name)
	}
	b := raw.Desc.Bounds.Intersect(n.Bounds)
	if !fixedControl(r, name, raw.Desc.Bounds) {
		b = b.Intersect(viewport(t, r))
	}
	if b.Empty() {
		t.Fatalf("no visible pointer target for %q: %v, %v", name, n.Bounds, raw.Desc.Bounds)
	}
	center := b.Min.Add(b.Size().Div(2))
	at := f32.Pt(float32(center.X), float32(center.Y))
	require(t, r.Input(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at},
	))
}

func button(t *testing.T, r *guitest.Rig, name string, want availability) platform.SemanticNode {
	t.Helper()
	n := reveal(t, r, name, platform.RoleButton)
	if n.Disabled != bool(want) || n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("want visible %q disabled=%t, got %+v", name, want, n)
	}
	return n
}

func without(features ...string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		for _, feature := range features {
			delete(f.Capabilities.Features, feature)
		}
		return nil
	}
}

func pending(method string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Handlers[method] = func(ctx context.Context, _ jsontext.Value) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil
	}
}

func failFirst(method string, setup func(*guitest.Fixture) error) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		if err := setup(f); err != nil {
			return err
		}
		var failed atomic.Bool
		reply := f.Handlers[method]
		f.Handlers[method] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			value, err := reply(ctx, raw)
			if err == nil && !failed.Swap(true) {
				return nil, rpc.NativeKind(rpc.ErrorUnavailable)
			}
			return value, err
		}
		return nil
	}
}
