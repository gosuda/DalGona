//go:build gui

package workspace

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	createBundle = "Create masked bundle"
	submit       = "Submit with consent"
	consent      = "I consent to sending the masked diagnostic bundle"
)

func bundle(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodBugBundle] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.BugBundleParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.Submit || req.ThreadID != guitest.ThreadID {
			return nil, fmt.Errorf("expected local preview for %s, got %+v", guitest.ThreadID, req)
		}
		return rpc.BugBundleResult{BundlePath: "/reports/masked.json", IssueURL: "https://example.invalid/issues/new?title=Desktop", RedactedCount: 2, Digest: strings.Repeat("a", 64), Title: "[dalgona] masked diagnostic report", Body: "## Summary\n- Synthetic gallery report."}, nil
	}
	return nil
}

func noConsent(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	if reveal(t, r, consent, platform.RoleCheckBox).Checked {
		t.Fatal("report consent was preselected")
	}
	button(t, r, submit, disabled)
	return button(t, r, createBundle, enabled)
}

func creating(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	noConsent(t, r)
	click(t, r, createBundle)
	require(t, r.WaitBusy(createBundle, "Creating"))
	button(t, r, submit, disabled)
	return button(t, r, createBundle, disabled)
}

func bundleFailed(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	noConsent(t, r)
	click(t, r, createBundle)
	observe(t, r, "unavailable", createBundle)
	if r.HasLabel("Copy bundle path") || r.HasLabel("Open issue draft") {
		t.Fatal("failed bundle creation exposed a draft")
	}
	return noConsent(t, r)
}

func preview(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	noConsent(t, r)
	click(t, r, createBundle)
	observe(t, r, "Bundle ready · 2 secrets masked", "/reports/masked.json", "Open issue draft")
	noConsent(t, r)
	button(t, r, "Copy bundle path", enabled)
	button(t, r, "Inspect failures", enabled)
	return button(t, r, "Open issue draft", enabled)
}

func retryPreview(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	bundleFailed(t, r)
	return preview(t, r)
}

func cancelPreview(t *testing.T, r *guitest.Rig) {
	require(t, r.Advance(0))
	preview(t, r)
	require(t, r.Key(key.NameEscape, 0))
	require(t, r.Until("report dismissed", func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleDialog {
				return false
			}
		}
		return !r.HasLabel(createBundle) && !r.HasLabel("Open issue draft")
	}))
	thread := r.Shell.Open()
	if tv, ok := r.View.Thread(thread); !ok || !tv.Live || thread.Endpoint != guitest.EndpointID || thread.Thread != guitest.ThreadID {
		t.Fatalf("cancelling preview did not restore the live thread: %+v", thread)
	}
}
