//go:build gui

package shell_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/composer"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestLongApprovalDoesNotPushActionsBelowWindow(t *testing.T) {
	for _, height := range []int{600, 800} {
		window := image.Rect(0, 0, 900, height)
		for name, command := range map[string]string{
			"300 characters": strings.Repeat("make test ", 30),
			"40 lines":       strings.Repeat(`make test\n`, 39) + "make build",
		} {
			t.Run(window.Max.String()+name, func(t *testing.T) {
				checkApprovalViewport(t, window, command)
			})
		}
	}
}

func checkApprovalViewport(t *testing.T, window image.Rectangle, command string) {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	dock, err := composer.New(composer.Host{})
	if err != nil {
		t.Fatal(err)
	}
	defer dock.Close()
	key := state.ThreadKey{Endpoint: "local", Thread: "t1"}
	request := state.RequestView{
		Key: state.RequestKey{Thread: key, Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true,
		Params: jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"` + command + `","cwd":"/work/repo"}`),
	}
	link := client.Link{Endpoint: key.Endpoint, Generation: 1}
	view := state.Snapshot{
		Endpoints: []state.EndpointView{{ID: key.Endpoint, Link: link, Label: "local", Kind: client.EndpointLocal, Phase: client.PhaseConnected, Live: true}},
		Threads:   []*state.ThreadView{{Key: key, Link: link, Live: true, Thread: state.ThreadSummary{ID: key.Thread, Name: "Build"}, Requests: []state.RequestView{request}}},
	}
	app := shell.New(shell.Config{Shaper: shaper, Window: "main", SidebarWidth: 360, Parts: shell.Parts{Composer: dock, Request: decision.NewDock()}})
	app.Adopt(key)
	var router input.Router
	frame := shell.Frame{View: view.View(), Still: true}
	for i := range 2 {
		gtx := layout.Context{Ops: new(op.Ops), Source: router.Source(), Constraints: layout.Exact(window.Size()), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Unix(1, int64(i))}
		app.Layout(gtx, frame)
		router.Frame(gtx.Ops)
		checkApprovalActions(t, window, router.AppendSemantics(nil))
	}
}

func checkApprovalActions(t *testing.T, window image.Rectangle, nodes []input.SemanticNode) {
	t.Helper()
	buttons := make(map[string]image.Rectangle)
	for _, n := range nodes {
		if n.Desc.Class == semantic.Button {
			buttons[n.Desc.Label] = n.Desc.Bounds
		}
	}
	for _, label := range []string{"Accept", "Accept for thread", "Decline", "Cancel and interrupt"} {
		if b := buttons[label]; b.Empty() || !b.In(window) {
			t.Errorf("%s bounds %v outside window %v before scrolling", label, b, window)
		}
	}
}

type minimumWindowRig struct {
	t       *testing.T
	ax      *accesstest.Frame
	app     *shell.Shell
	router  *input.Router
	scale   float32
	nodes   []input.SemanticNode
	intents []state.Intent
	step    int
}

func TestMinimumWindowDockBudget320(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scale  float32
		header int
	}{
		{"idle 1x", 1, 96},
		{"idle 2x", 2, 80},
	} {
		t.Run(tc.name, func(t *testing.T) { checkIdleMinimumWindow(t, tc.scale, tc.header) })
	}
	t.Run("deciding 2x", func(t *testing.T) { checkDecidingMinimumWindow(t) })
}

func newDecidingMinimumWindowRig(t *testing.T) (*minimumWindowRig, *state.View) {
	t.Helper()
	command := strings.Repeat("make test ", 30)
	request := state.RequestView{
		Key: state.RequestKey{Thread: state.ThreadKey{Endpoint: "local", Thread: "t1"}, Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true,
		Params: jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"` + command + `","cwd":"/work/repo"}`),
	}
	return buildMinimumWindowRig(t, 2, request)
}

func buildMinimumWindowRig(t *testing.T, scale float32, requests ...state.RequestView) (*minimumWindowRig, *state.View) {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	dock, err := composer.New(composer.Host{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dock.Close)
	threadKey := state.ThreadKey{Endpoint: "local", Thread: "t1"}
	link := client.Link{Endpoint: threadKey.Endpoint, Generation: 1}
	thread := &state.ThreadView{Key: threadKey, Link: link, Live: true, Thread: state.ThreadSummary{ID: threadKey.Thread, Name: "Build"}}
	thread.Requests = requests
	draftKey := state.DraftKey{Endpoint: threadKey.Endpoint, Window: "main", Thread: threadKey.Thread}
	view := state.Snapshot{
		Endpoints: []state.EndpointView{{ID: threadKey.Endpoint, Link: link, Label: "local", Kind: client.EndpointLocal, Phase: client.PhaseConnected, Live: true}},
		Threads:   []*state.ThreadView{thread},
		Drafts:    map[state.DraftKey]state.Draft{draftKey: {Text: "keep this draft", Revision: 1}},
	}
	rig := &minimumWindowRig{t: t, ax: accesstest.New(), router: new(input.Router), scale: scale}
	rig.app = shell.New(shell.Config{
		Shaper: shaper, Window: "main", SidebarWidth: 360,
		Parts:  shell.Parts{Composer: dock, Request: decision.NewDock()},
		Submit: func(intent state.Intent) { rig.intents = append(rig.intents, intent) },
	})
	rig.app.Adopt(threadKey)
	return rig, view.View()
}

func (r *minimumWindowRig) frame(v *state.View) {
	r.step++
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops: ops, Source: r.router.Source(), Constraints: layout.Exact(image.Pt(320, 320)),
		Metric: unit.Metric{PxPerDp: 1, PxPerSp: r.scale}, Now: time.Unix(1, int64(r.step)),
	}
	gtx = r.ax.Begin(gtx)
	r.app.Layout(gtx, shell.Frame{View: v, Still: true})
	r.router.Frame(gtx.Ops)
	r.ax.End(r.t, gtx)
	r.nodes = r.router.AppendSemantics(nil)
}

func (r *minimumWindowRig) press(v *state.View, name key.Name) {
	r.router.Queue(key.Event{Name: name, State: key.Press}, key.Event{Name: name, State: key.Release})
	r.frame(v)
}

func (r *minimumWindowRig) bounds(label string) (image.Rectangle, bool) {
	for _, n := range r.nodes {
		if n.Desc.Label == label && !n.Desc.Bounds.Empty() {
			return n.Desc.Bounds, true
		}
	}
	return image.Rectangle{}, false
}

func (r *minimumWindowRig) button(label string) (image.Rectangle, bool) {
	for _, n := range r.nodes {
		if n.Desc.Class == semantic.Button && n.Desc.Label == label && !n.Desc.Bounds.Empty() {
			return n.Desc.Bounds, true
		}
	}
	return image.Rectangle{}, false
}

func (r *minimumWindowRig) fieldBounds() (image.Rectangle, bool) {
	for _, n := range r.ax.Nodes {
		if n.Role == platform.RoleTextField && n.Name == "Message" {
			return n.Bounds, true
		}
	}
	return image.Rectangle{}, false
}

func checkIdleMinimumWindow(t *testing.T, scale float32, header int) {
	t.Helper()
	rig, view := buildMinimumWindowRig(t, scale)
	rig.frame(view)
	dock := checkReadingClearance(t, rig, header)
	checkFirstPaintComposer(t, rig, dock)
}

func checkReadingClearance(t *testing.T, rig *minimumWindowRig, header int) image.Rectangle {
	t.Helper()
	window := image.Rect(0, 0, 320, 320)
	transcript, dock := mustBounds(t, rig, "Transcript"), mustBounds(t, rig, "Composer dock")
	if transcript.Dy() < 96 || transcript.Min.Y > header {
		t.Errorf("reading %v: want at least 96 dp below a header of at most %d dp", transcript, header)
	}
	if transcript.Max.Y != dock.Min.Y || dock.Max.Y != window.Max.Y || !dock.In(window) {
		t.Errorf("transcript %v and dock %v must meet and end at the window bottom %v", transcript, dock, window)
	}
	return dock
}

func checkFirstPaintComposer(t *testing.T, rig *minimumWindowRig, dock image.Rectangle) {
	t.Helper()
	window := image.Rect(0, 0, 320, 320)
	field := mustFieldBounds(t, rig)
	if !field.In(window) || !field.In(dock) {
		t.Errorf("composer field %v must be on the first paint inside the dock %v", field, dock)
	}
	send, ok := rig.button("Send")
	if !ok || send.Empty() || !send.In(window) || send.Min.Y < field.Min.Y {
		t.Errorf("Send %v must follow the field %v inside %v on the first paint", send, field, window)
	}
}

func mustBounds(t *testing.T, rig *minimumWindowRig, label string) image.Rectangle {
	t.Helper()
	bounds, ok := rig.bounds(label)
	if !ok {
		t.Fatalf("no bounds for %q", label)
	}
	return bounds
}

func mustFieldBounds(t *testing.T, rig *minimumWindowRig) image.Rectangle {
	t.Helper()
	bounds, ok := rig.fieldBounds()
	if !ok {
		t.Fatalf("no Message text field")
	}
	return bounds
}

func checkDecidingMinimumWindow(t *testing.T) {
	t.Helper()
	rig, view := newDecidingMinimumWindowRig(t)
	rig.frame(view)
	checkRequestToolbar(t, rig)
	checkRequestFooter(t, rig)
	checkFocusedApprovalKeys(t)
}

func checkRequestToolbar(t *testing.T, rig *minimumWindowRig) {
	t.Helper()
	window := image.Rect(0, 0, 320, 320)
	toolbar := image.Rect(0, 0, 320, 56)
	if title, ok := rig.bounds("Build"); !ok || !title.In(toolbar) {
		t.Errorf("target title %v must sit in the %v toolbar", title, toolbar)
	}
	dock := mustBounds(t, rig, "Composer dock")
	if dock.Min.Y > 56 || dock.Dy() < 264 || dock.Max.Y != window.Max.Y {
		t.Errorf("request dock %v must reserve 264 dp below the 56 dp toolbar in %v", dock, window)
	}
	headingZone := image.Rect(0, 56, 320, 56+88)
	if heading, ok := rig.bounds("Approval required"); !ok || !heading.In(headingZone) {
		t.Errorf("pinned heading %v must sit in the %v heading reserve", heading, headingZone)
	}
}

func checkRequestFooter(t *testing.T, rig *minimumWindowRig) {
	t.Helper()
	footerZone := image.Rect(0, 56+88+64, 320, 320-4)
	accept, more := mustButton(t, rig, "Accept"), mustButton(t, rig, "More actions")
	if !accept.In(footerZone) {
		t.Errorf("Accept %v must sit in the footer reserve %v", accept, footerZone)
	}
	if !more.In(footerZone) || more.Min.Y < accept.Max.Y {
		t.Errorf("More actions %v must follow Accept %v inside %v", more, accept, footerZone)
	}
	for _, label := range []string{"Accept for thread", "Decline", "Cancel and interrupt"} {
		if hidden, ok := rig.button(label); ok {
			t.Errorf("%s %v is exposed before More actions is opened", label, hidden)
		}
	}
	field := mustFieldBounds(t, rig)
	if !field.Empty() && field.Min.Y < more.Max.Y {
		t.Errorf("draft field %v must stay below More actions %v (a wholly below-window draft has empty intersected bounds)", field, more)
	}
}

func mustButton(t *testing.T, rig *minimumWindowRig, label string) image.Rectangle {
	t.Helper()
	bounds, ok := rig.button(label)
	if !ok {
		t.Fatalf("no button named %q", label)
	}
	return bounds
}

func checkFocusedApprovalKeys(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		key      key.Name
		decision string
	}{
		{"Y", "accept"}, {"A", "acceptForSession"}, {"N", "decline"}, {key.NameEscape, "cancel"},
	} {
		t.Run(string(tc.key), func(t *testing.T) {
			rig, view := newDecidingMinimumWindowRig(t)
			rig.frame(view)
			rig.frame(view)
			rig.press(view, tc.key)
			rig.press(view, tc.key)
			checkCompactReply(t, rig.intents, tc.decision)
		})
	}
}

func checkCompactReply(t *testing.T, intents []state.Intent, want string) {
	t.Helper()
	answers := 0
	for _, intent := range intents {
		answer, ok := intent.(state.Answer)
		if !ok {
			continue
		}
		answers++
		var reply struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(answer.Result, &reply); err != nil {
			t.Fatal(err)
		}
		key := state.RequestKey{Thread: state.ThreadKey{Endpoint: "local", Thread: "t1"}, Request: "r1"}
		if answer.Request != key || answer.Link != (client.Link{Endpoint: "local", Generation: 1}) || reply.Decision != want {
			t.Errorf("got reply %+v, want %s on %v at generation 1", answer, want, key)
		}
	}
	if answers != 1 {
		t.Errorf("repeated shortcut sent %d answers, want one %s", answers, want)
	}
}
