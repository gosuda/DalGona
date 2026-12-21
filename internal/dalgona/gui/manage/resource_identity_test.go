//go:build gui

package manage

import (
	"image"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func (r *rig) frameAx(ax *accesstest.Frame, p shell.Panel) {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops: ops, Now: r.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1100, 2400)), Source: r.router.Source(),
	}
	gtx = ax.Begin(gtx)
	p.Layout(gtx, r.env())
	r.router.Frame(ops)
	ax.End(r.t, gtx)
	r.nodes = r.router.AppendSemantics(nil)
}

func TestResourceIdentityFilesFilterRejectsStaleSlotAndActivatesSurvivor(t *testing.T) {
	r, p, _ := filesRig(t)
	ax := accesstest.New()
	r.frameAx(ax, p)
	folder := ax.Find(t, "Folder src", platform.RoleButton)
	cFile := ax.Find(t, "File c.txt", platform.RoleButton)
	r.typeInto(p, "Filter names", "c.txt")
	r.frameAx(ax, p)
	snap := ax.Tree.Snapshot()
	if _, ok := snap.Node(folder.ID); ok {
		t.Fatalf("stale folder node %q survived into the filtered snapshot", folder.ID)
	}
	if _, ok := snap.Node(cFile.ID); !ok {
		t.Fatalf("surviving c.txt node %q vanished when its slot changed", cFile.ID)
	}
	err := ax.Tree.Request(platform.AccessibilityIntent{Node: folder.ID, Revision: snap.Revision(), Action: platform.ActionActivate})
	if err == nil {
		t.Fatal("activation of the stale folder node was accepted after its slot was replaced")
	}
	r.frameAx(ax, p)
	if reads := r.daemon.sent(rpc.MethodWorkspaceRead); len(reads) != 0 || p.doc.path != "" {
		t.Fatalf("stale activation read %d files into %q, want none", len(reads), p.doc.path)
	}
	err = ax.Tree.Request(platform.AccessibilityIntent{Node: cFile.ID, Revision: ax.Tree.Snapshot().Revision(), Action: platform.ActionActivate})
	if err != nil {
		t.Fatalf("activating the surviving c.txt node: %v", err)
	}
	r.frameAx(ax, p)
	r.settle(p, &p.work)
	checkSurvivingFile(t, r, p)
}

func checkSurvivingFile(t *testing.T, r *rig, p *Files) {
	t.Helper()
	if got := p.doc.text.Text(); got != "remove me" {
		t.Fatalf("surviving node loaded %q, want the c.txt bytes", got)
	}
	reads := r.daemon.sent(rpc.MethodWorkspaceRead)
	if len(reads) == 0 {
		t.Fatal("activating the surviving node sent no workspace reads")
	}
	for _, c := range reads {
		if got := params[rpc.WorkspaceReadParams](t, c); got.Path != "c.txt" {
			t.Fatalf("read %+v, want every read bound to c.txt", got)
		}
	}
}

func TestResourceIdentityEndpointInsertionKeepsResourceIdentity(t *testing.T) {
	front := client.EndpointID("-front")
	r := newRig(t)
	r.connect(localEndpoint, remoteEndpoint)
	r.daemon.onAt(localEndpoint, rpc.MethodThreadList, func(call) (any, error) {
		return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "t1", Name: "Local archived"}}}, nil
	})
	r.daemon.onAt(remoteEndpoint, rpc.MethodThreadList, func(call) (any, error) {
		return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "t9", Name: "Builder archived"}}}, nil
	})
	r.daemon.onAt(front, rpc.MethodThreadList, func(call) (any, error) {
		return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "t0", Name: "Front archived"}}}, nil
	})
	p := r.panels.Archived
	p.Opened(shell.Route{Panel: "archived", Thread: localThread})
	r.settle(p, &p.work)
	ax := accesstest.New()
	r.frameAx(ax, p)
	local := ax.Find(t, string(localEndpoint)+" · Connected", platform.RoleButton)
	builder := ax.Find(t, string(remoteEndpoint)+" · Connected", platform.RoleButton)
	r.connect(front)
	r.frameAx(ax, p)
	snap := ax.Tree.Snapshot()
	if n, ok := snap.Node(local.ID); !ok || n.Name != string(localEndpoint)+" · Connected" {
		t.Fatalf("retained local node %q maps to %+v present=%v in the inserted snapshot", local.ID, n, ok)
	}
	if n, ok := snap.Node(builder.ID); !ok || n.Name != string(remoteEndpoint)+" · Connected" {
		t.Fatalf("retained builder node %q maps to %+v present=%v in the inserted snapshot", builder.ID, n, ok)
	}
	err := ax.Tree.Request(platform.AccessibilityIntent{Node: local.ID, Revision: ax.Tree.Snapshot().Revision(), Action: platform.ActionActivate})
	if err != nil {
		t.Fatalf("activating the retained local node: %v", err)
	}
	r.frameAx(ax, p)
	if p.endpoint != localEndpoint {
		t.Fatalf("retained local activation switched the endpoint to %q, want it to stay on its own resource %q", p.endpoint, localEndpoint)
	}
	err = ax.Tree.Request(platform.AccessibilityIntent{Node: builder.ID, Revision: ax.Tree.Snapshot().Revision(), Action: platform.ActionActivate})
	if err != nil {
		t.Fatalf("activating the retained builder node: %v", err)
	}
	r.frameAx(ax, p)
	r.settle(p, &p.work)
	if p.endpoint != remoteEndpoint {
		t.Fatalf("endpoint is %q, want the activated builder %q", p.endpoint, remoteEndpoint)
	}
	r.mustShow("Unarchive Builder archived")
}
