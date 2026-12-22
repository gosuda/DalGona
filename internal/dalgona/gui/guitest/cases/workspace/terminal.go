//go:build gui

package workspace

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	browseTerminals = "Browse running terminals"
	refreshList     = "Refresh running terminals"
	attach          = "Attach to terminal build-log"
)

func terminals(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodTerminalList] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.TerminalListParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.WorkspaceID != workspaceID {
			return nil, fmt.Errorf("unknown terminal workspace %q", req.WorkspaceID)
		}
		return rpc.TerminalListResult{Terminals: []rpc.TerminalListing{{
			Identity: rpc.TerminalIdentity{TerminalID: "build-log", RunnerID: "local", Root: "/workspace/dalgona"},
			Status:   rpc.TerminalStatus{State: "running"}, WriterPresent: true,
		}}}, nil
	}
	return nil
}

func prelaunch(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	tv, ok := r.View.Thread(r.Shell.Open())
	if !ok || tv.EffectiveSandbox != "off" || tv.Thread.Cwd != "/workspace/dalgona" {
		t.Fatalf("expected a fallback sandbox and fixture workspace, got %+v", tv)
	}
	observe(t, r, "Endpoint: local", "Shell: the runner's interactive shell", "Workspace root: "+tv.Thread.Cwd, "Sandbox: "+tv.EffectiveSandbox)
	button(t, r, browseTerminals, enabled)
	return button(t, r, "Start terminal", enabled)
}

func blockedTerminal(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	observe(t, r, "does not offer interactive terminals")
	button(t, r, browseTerminals, disabled)
	return button(t, r, "Start terminal", disabled)
}

func deniedTerminal(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	click(t, r, browseTerminals)
	observe(t, r, "Denied: the workspace was not authorized")
	return button(t, r, browseTerminals, enabled)
}

func inventoryControl(t *testing.T, r *guitest.Rig, want availability) platform.SemanticNode {
	t.Helper()
	require(t, r.Until("terminal workspace opened", func() bool {
		_, pending := r.Button(browseTerminals)
		return !pending
	}))
	observe(t, r, refreshList)
	require(t, r.Until("terminal list response", func() bool {
		node, ok := r.Button(refreshList)
		return ok && node.Desc.Disabled == bool(want)
	}))
	area := viewport(t, r)
	raw, _ := r.Button(refreshList)
	wheel(t, r, area, raw.Desc.Bounds.Min.Y-area.Min.Y)
	require(t, r.Until("terminal refresh control inside the list", func() bool {
		node, ok := r.Button(refreshList)
		return ok && !node.Desc.Bounds.Empty() && node.Desc.Bounds.In(viewport(t, r))
	}))
	return button(t, r, refreshList, want)
}

func listing(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	click(t, r, browseTerminals)
	return inventoryControl(t, r, disabled)
}

func noTerminals(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodTerminalList] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.TerminalListResult{}, nil
	}
	return nil
}

func emptyList(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	click(t, r, browseTerminals)
	refresh := inventoryControl(t, r, enabled)
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && strings.HasPrefix(n.Name, "Attach to terminal ") {
			t.Fatalf("unexpected attachment offered: %s", n.Name)
		}
	}
	if r.HasLabel("Running terminals did not list:") {
		t.Fatal("failed request in place of empty inventory")
	}
	return refresh
}

func running(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	click(t, r, browseTerminals)
	observe(t, r, attach, "running · read only; another attachment is typing")
	button(t, r, refreshList, enabled)
	return button(t, r, attach, enabled)
}

func failedList(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	click(t, r, browseTerminals)
	observe(t, r, "Running terminals did not list:")
	return inventoryControl(t, r, enabled)
}

func retryList(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	failedList(t, r)
	click(t, r, refreshList)
	observe(t, r, attach)
	if r.HasLabel("Running terminals did not list:") {
		t.Fatal("successful refresh retained the list error")
	}
	return button(t, r, attach, enabled)
}
