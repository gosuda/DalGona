package model_test

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

func TestStartGateErrorPreservesWrappedTransportErrorsWhileGateIsLive(t *testing.T) {
	t.Parallel()
	gateCtx, gate := model.NewStartGate(t.Context(), time.Minute)
	defer gate.Close()

	wrappedDeadline := &url.Error{Op: "Post", URL: "https://example.invalid/v1/chat/completions", Err: context.DeadlineExceeded}
	gotDeadline := gate.Error(gateCtx, wrappedDeadline)
	if !errors.Is(gotDeadline, context.DeadlineExceeded) {
		t.Fatalf("deadline error = %v, want context.DeadlineExceeded preserved", gotDeadline)
	}
	if urlErr, ok := errors.AsType[*url.Error](gotDeadline); !ok || urlErr != wrappedDeadline {
		t.Fatalf("deadline wrapper = %T (%v), want original *url.Error", gotDeadline, gotDeadline)
	}

	wrappedCancel := &url.Error{Op: "Post", URL: "https://example.invalid/v1/chat/completions", Err: context.Canceled}
	gotCancel := gate.Error(gateCtx, wrappedCancel)
	if !errors.Is(gotCancel, context.Canceled) {
		t.Fatalf("cancel error = %v, want context.Canceled preserved", gotCancel)
	}
	if urlErr, ok := errors.AsType[*url.Error](gotCancel); !ok || urlErr != wrappedCancel {
		t.Fatalf("cancel wrapper = %T (%v), want original *url.Error", gotCancel, gotCancel)
	}
}

func TestStartGateErrorReturnsGateCauseWhenTriggered(t *testing.T) {
	t.Parallel()
	parentCtx, cancelParent := context.WithCancelCause(t.Context())
	gateCtx, gate := model.NewStartGate(parentCtx, 10*time.Millisecond)
	defer gate.Close()

	<-gateCtx.Done()
	wrappedDeadline := &url.Error{Op: "Post", URL: "https://example.invalid/v1/chat/completions", Err: context.DeadlineExceeded}
	if got := gate.Error(gateCtx, wrappedDeadline); !errors.Is(got, model.ErrStreamStartTimeout) {
		t.Fatalf("timed-out gate error = %v, want ErrStreamStartTimeout", got)
	}

	sentinel := errors.New("caller stop cause")
	parentCtx2, cancelParent2 := context.WithCancelCause(t.Context())
	gateCtx2, gate2 := model.NewStartGate(parentCtx2, time.Minute)
	defer gate2.Close()
	cancelParent2(sentinel)
	cancelParent(nil)
	if got := gate2.Error(gateCtx2, wrappedDeadline); !errors.Is(got, sentinel) {
		t.Fatalf("canceled parent cause = %v, want %v", got, sentinel)
	}
}
