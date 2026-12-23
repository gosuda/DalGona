package rpcserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestBugBundleSubmitRefusesTamperedUnredactedBundle(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	var submitCalls atomic.Int32
	var submittedBody string
	c := r.connectNative(ServeOptions{
		BugSubmit: func(_ context.Context, req BugSubmitRequest) (string, error) {
			submitCalls.Add(1)
			submittedBody = req.Body
			return "https://github.com/gosuda/dalgona/issues/7", nil
		},
	})
	var preview rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, map[string]any{"note": "tamper-note", "submit": false}, &preview)

	fakeGitHub := "ghp_" + "0123456789abcdef0123456789abcdef0123"
	tampered := "planted " + fakeGitHub + "\n"
	if err := os.WriteFile(preview.BundlePath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(tampered))

	resp := c.call(rpc.MethodBugBundle, map[string]any{
		"submit":     true,
		"note":       "tamper-note",
		"bundlePath": preview.BundlePath,
		"digest":     hex.EncodeToString(sum[:]),
	})
	if strings.Contains(submittedBody, fakeGitHub) {
		t.Fatalf("submitted issue body leaked stored secret: %q", submittedBody)
	}
	if resp.Error == nil || resp.Error.Code != rpc.CodeInvalidParams || submitCalls.Load() != 0 {
		t.Fatalf("tampered bundle submit = %+v calls=%d, want -32602 and no BugSubmit", resp, submitCalls.Load())
	}
}
