//go:build gui

package manage

import (
	"encoding/json/jsontext"
	"sync"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func TestServersDismissedWriteReleasesOtherWindowsBeforeReopening(t *testing.T) {
	r, first := serversRig(t, stableServerInventory())
	r.daemon.onAt(remoteEndpoint, rpc.MethodMCPConfigWrite, func(call) (any, error) {
		return rpc.MCPConfigWriteResult{Version: "v2"}, nil
	})
	gate := r.daemon.gate(rpc.MethodMCPConfigWrite)
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	r.click(first, "Remove alpha")
	waitSent(t, r.daemon, rpc.MethodMCPConfigWrite, 1)
	second := New(r.hub).Servers
	second.Opened(shell.Route{Panel: "mcp", Thread: remoteThread})
	r.settle(second, &second.work)
	if !r.button("Edit alpha").Desc.Disabled {
		t.Fatal("another window could edit during the write")
	}
	finish()
	first.work.running.Wait()
	r.frame(second)
	if r.button("Edit alpha").Desc.Disabled {
		t.Error("another window still requires the dismissed panel to render")
	}
	first.Opened(shell.Route{Panel: "mcp", Thread: localThread})
	first.Opened(shell.Route{Panel: "mcp", Thread: remoteThread})
	r.settle(first, &first.work)
	r.mustHide("Outcome unknown on builder")
	if r.button("Edit alpha").Desc.Disabled {
		t.Fatal("returning to the original thread lost the successful result")
	}
}

func TestServersDismissedReceiptReleasesOtherWindowsBeforeReopening(t *testing.T) {
	for _, receipt := range []rpc.OperationRecord{
		{State: "succeeded", Method: rpc.MethodMCPConfigWrite, Result: jsontext.Value(`{"version":"v2"}`)},
		{State: "failed", Method: rpc.MethodMCPConfigWrite, Error: rpc.NativeKind(rpc.ErrorStaleRevision)},
	} {
		t.Run(receipt.State, func(t *testing.T) {
			r, first, _ := stableServerInventory().unresolvedEdit(t, "alpha", "Command", "alpha-mcp2")
			r.daemon.onAt(remoteEndpoint, rpc.MethodOperationRead, func(call) (any, error) { return receipt, nil })
			gate := r.daemon.gate(rpc.MethodOperationRead)
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			r.click(first, "Check outcome")
			waitSent(t, r.daemon, rpc.MethodOperationRead, 1)
			second := New(r.hub).Servers
			route := shell.Route{Panel: "mcp", Thread: remoteThread}
			second.Opened(route)
			r.settle(second, &second.work)
			if !r.button("Edit alpha").Desc.Disabled {
				t.Fatal("another window could edit before the receipt arrived")
			}
			finish()
			first.work.running.Wait()
			r.frame(second)
			if r.button("Edit alpha").Desc.Disabled {
				t.Error("another window still requires the dismissed receipt owner to render")
			}
			first.Opened(route)
			r.settle(first, &first.work)
			r.mustHide("Check outcome")
			if receipt.State == "failed" {
				checkConflictKept(t, first)
			} else {
				r.mustShow("Saved: alpha.")
				r.mustHide("Save server")
			}
		})
	}
}

func TestServersDismissedFailedReceiptKeepsDraftAcrossThreads(t *testing.T) {
	r, p, _ := changingInventory().unresolvedEdit(t, "alpha", "Command", "alpha-mcp2")
	other := remoteThread
	other.Thread = "another-thread"
	r.daemon.thread(other, "Other workspace view", "", "/work/remote")
	r.open(other)
	r.daemon.onAt(remoteEndpoint, rpc.MethodOperationRead, func(call) (any, error) {
		return rpc.OperationRecord{State: "failed", Method: rpc.MethodMCPConfigWrite, Error: rpc.NativeKind(rpc.ErrorStaleRevision)}, nil
	})
	gate := r.daemon.gate(rpc.MethodOperationRead)
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	r.click(p, "Check outcome")
	waitSent(t, r.daemon, rpc.MethodOperationRead, 1)
	finish()
	p.work.running.Wait()
	p.Opened(shell.Route{Panel: "mcp", Thread: other})
	r.settle(p, &p.work)
	r.mustHide("Save server")
	r.mustHide("alpha-mcp2")
	r.click(p, "Remove alpha")
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	p.Opened(shell.Route{Panel: "mcp", Thread: remoteThread})
	r.settle(p, &p.work)
	checkConflictKept(t, p)
	r.mustShow("Your edits are kept below")
	r.mustHide("Check outcome")
}

func TestRenameKeepsKeyboardFocusWhileBusy(t *testing.T) {
	r := renameRig(t)
	p := r.panels.Rename
	r.daemon.on(rpc.MethodThreadNameSet, func(call) (any, error) { return struct{}{}, nil })
	gate := r.daemon.gate(rpc.MethodThreadNameSet)
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	r.typeInto(p, "New title", "Fresh title")
	r.focus(p, p.save.Tag())
	r.key(p, key.NameReturn, 0)
	waitSent(t, r.daemon, rpc.MethodThreadNameSet, 1)
	r.frame(p)
	if !r.focused(p.save.Tag()) {
		t.Fatal("Rename dropped focus while saving")
	}
	r.key(p, key.NameReturn, 0)
	finish()
	r.settle(p, &p.work)
	if got := len(r.daemon.sent(rpc.MethodThreadNameSet)); got != 1 {
		t.Fatalf("repeated activation sent %d renames", got)
	}
}
