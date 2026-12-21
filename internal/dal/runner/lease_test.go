//go:build !windows

package runner

import (
	"context"
	"net"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestProcessSpecLeaseWireRoundTrip(t *testing.T) {
	raw, err := encodeProcessSpec(ProcessSpec{
		ID:      "lease-wire",
		Argv:    []string{"sh", "-c", "sleep 30"},
		Dir:     t.TempDir(),
		Sandbox: Sandbox{Mode: SandboxOff},
		Lease:   450 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("encodeProcessSpec: %v", err)
	}
	decoded, err := decodeProcessSpec(raw)
	if err != nil {
		t.Fatalf("decodeProcessSpec: %v", err)
	}
	if decoded.Lease != 450*time.Millisecond {
		t.Fatalf("decoded.Lease = %v, want 450ms", decoded.Lease)
	}
}

const remoteLeaseDuration = 300 * time.Millisecond

func TestRemoteProcessLeaseRenewAndExpire(t *testing.T) {
	local := newLocalContractRunner(t).(*Local)
	remote := newPipedRemoteContract(t, t.Context(), local)
	gate := newShimGate(t, "group")
	spec := ProcessSpec{
		ID:      "remote-lease",
		Argv:    []string{"sh", "-c", "echo ready; exec sleep 30"},
		Dir:     t.TempDir(),
		Sandbox: Sandbox{Mode: SandboxOff},
		Env:     gate.env(nil),
	}
	if err := remote.Start(t.Context(), spec); err != nil {
		t.Fatalf("remote Start: %v", err)
	}
	t.Cleanup(func() { stopRemoteLeaseChild(t, local, spec.ID) })
	t.Cleanup(gate.release)
	if err := gate.listener.(*net.UnixListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	gate.await(t)
	if data := waitForBoundedOutput(t, local, spec.ID, 5*time.Second); string(data) != "ready\n" {
		t.Fatalf("remote child readiness = %q", data)
	}
	dir := filepath.Join(local.dir, spec.ID)
	deadline := setRemoteLease(t, remote, dir, spec.ID)
	for range 3 {
		deadline = renewRemoteLease(t, remote, dir, spec.ID, deadline)
	}
	if err := gate.conn.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatalf("release remote child group: %v", err)
	}
	gate.release()
	requireRemoteLeaseExpiry(t, local, spec.ID, deadline)
}

func requireRemoteLeaseExpiry(t *testing.T, local *Local, id string, deadline time.Time) {
	t.Helper()
	state := waitForExit(t, local, id)
	if state.Exit == nil || state.Alive || state.Exit.Code == 0 || state.Exit.Signal != syscall.SIGTERM.String() {
		t.Fatalf("want lease termination after renewals stopped: %+v", state)
	}
	if state.Exit.EndedAt.Before(deadline) {
		t.Fatalf("remote child terminated at %v before deadline %v", state.Exit.EndedAt, deadline)
	}
}

func stopRemoteLeaseChild(t *testing.T, local *Local, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := local.Signal(ctx, id, SignalKill); err != nil {
		t.Errorf("cleanup process %s: %v", id, err)
	}
	if err := waitShimExit(local, id); err != nil {
		t.Errorf("wait for shim %s: %v", id, err)
	}
}

func renewRemoteLease(t *testing.T, remote Runner, dir, id string, previous time.Time) time.Time {
	t.Helper()
	var termAt time.Time
	if delivery, due := shimControlSignal(dir, previous, &termAt); !due || delivery.signal != SignalTerm {
		t.Fatalf("expected TERM at original deadline %v, got %+v", previous, delivery)
	}
	next := setRemoteLease(t, remote, dir, id)
	if !next.After(previous) {
		t.Fatalf("remote renewal did not advance deadline: %v -> %v", previous, next)
	}
	termAt = time.Time{}
	if delivery, due := shimControlSignal(dir, previous, &termAt); due {
		t.Fatalf("renewed lease still signaled at previous deadline %v: %+v", previous, delivery)
	}
	out, err := remote.Read(t.Context(), id, 0)
	if err != nil {
		t.Fatalf("remote Read: %v", err)
	}
	if out.Exit != nil || !out.Alive {
		t.Fatalf("remote leased process not alive while renewed: %+v", out)
	}
	return next
}

func setRemoteLease(t *testing.T, remote Runner, dir, id string) time.Time {
	t.Helper()
	earliest := time.Now().Add(remoteLeaseDuration)
	if err := RenewProcessLease(t.Context(), remote, id, remoteLeaseDuration); err != nil {
		t.Fatalf("RenewProcessLease: %v", err)
	}
	latest := time.Now().Add(remoteLeaseDuration)
	deadline, ok := readLeaseDeadline(dir)
	if !ok || deadline.Before(earliest) || deadline.After(latest) {
		t.Fatalf("remote lease deadline = %v, want between %v and %v", deadline, earliest, latest)
	}
	return deadline
}
