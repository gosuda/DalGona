package runner

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"sync"
	"testing"
	"time"
)

type holdWriteUntilEOFTransport struct {
	reader     *io.PipeReader
	writer     *io.PipeWriter
	onRequest  func(id int64, w *io.PipeWriter)
	waitReader <-chan struct{}
	holdID     int64
	closeOnce  sync.Once
}

func newHoldWriteTransport(holdID int64, onRequest func(id int64, w *io.PipeWriter)) *holdWriteUntilEOFTransport {
	pr, pw := io.Pipe()
	return &holdWriteUntilEOFTransport{
		reader:    pr,
		writer:    pw,
		holdID:    holdID,
		onRequest: onRequest,
	}
}

func (t *holdWriteUntilEOFTransport) Read(p []byte) (int, error) {
	return t.reader.Read(p)
}

func (t *holdWriteUntilEOFTransport) Write(p []byte) (int, error) {
	msg, err := parseRPC(p)
	if err != nil {
		return 0, err
	}
	id, err := valueInt(msg.id)
	if err != nil {
		return 0, err
	}
	t.onRequest(id, t.writer)
	if id == t.holdID && t.waitReader != nil {
		<-t.waitReader
	}
	return len(p), nil
}

func (t *holdWriteUntilEOFTransport) Close() error {
	t.closeOnce.Do(func() {
		_ = t.writer.Close()
		_ = t.reader.Close()
	})
	return nil
}

func initReplyLine() string {
	return `{"jsonrpc":"2.0","id":1,"result":{"environmentInfo":{"executorVersion":"` + binaryVersion() + `"}}}` + "\n"
}

func TestRemoteDeliversDecodedReplyWhenEOFFollowsImmediately(t *testing.T) {
	t.Parallel()
	t.Run("success reply before EOF", testRemoteSuccessReplyBeforeEOF)
	t.Run("typed remote error before EOF", testRemoteTypedErrorBeforeEOF)
}

func testRemoteSuccessReplyBeforeEOF(t *testing.T) {
	t.Parallel()
	tr := newSingleReplyEOFTransport(`{"jsonrpc":"2.0","id":2,"result":{}}` + "\n")
	remote := mustNewEOFRemote(t, "box-eof-ok", tr)
	defer func() { _ = remote.Close() }()

	if err := remote.Remove(t.Context(), "/workspace/file.txt"); err != nil {
		t.Fatalf("Remove error = %v, want decoded nil success", err)
	}
}

func testRemoteTypedErrorBeforeEOF(t *testing.T) {
	t.Parallel()
	reply := `{"jsonrpc":"2.0","id":2,"error":{"code":-32002,"message":"file does not exist"}}` + "\n"
	tr := newSingleReplyEOFTransport(reply)
	remote := mustNewEOFRemote(t, "box-eof-err", tr)
	defer func() { _ = remote.Close() }()

	if err := remote.Remove(t.Context(), "/workspace/missing.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Remove error = %v, want fs.ErrNotExist", err)
	}
}

func newSingleReplyEOFTransport(reply string) *holdWriteUntilEOFTransport {
	return newHoldWriteTransport(2, func(id int64, w *io.PipeWriter) {
		if id == 1 {
			_, _ = w.Write([]byte(initReplyLine()))
			return
		}
		if id == 2 {
			_, _ = w.Write([]byte(reply))
			_ = w.Close()
		}
	})
}

func mustNewEOFRemote(t *testing.T, name string, tr *holdWriteUntilEOFTransport) *Remote {
	t.Helper()
	remote, err := NewRemote(t.Context(), name, tr)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	tr.waitReader = remote.readerDone
	return remote
}

func TestRemoteSettlesUnansweredIDsOnEOFAndCoversIdleShutdown(t *testing.T) {
	t.Parallel()
	t.Run("EOF settles unanswered IDs before later cancellation", testRemoteAnsweredVersusUnansweredEOF)
	t.Run("caller cancellation leaves idle shutdown unblocked", testRemoteIdleShutdownAndCancel)
}

func testRemoteAnsweredVersusUnansweredEOF(t *testing.T) {
	t.Parallel()
	unansweredReady := make(chan struct{})
	tr := newHoldWriteTransport(2, func(id int64, w *io.PipeWriter) {
		if id == 1 {
			_, _ = w.Write([]byte(initReplyLine()))
			return
		}
		if id == 2 {
			<-unansweredReady
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` + "\n"))
			_ = w.Close()
		}
	})
	remote := mustNewEOFRemote(t, "box-pair", tr)
	defer func() { _ = remote.Close() }()

	idAnswered, chAnswered := mustBeginID(t, remote, 2)
	idUnanswered, chUnanswered := mustBeginID(t, remote, 3)
	idCanceled, chCanceled := mustBeginID(t, remote, 4)
	close(unansweredReady)

	mustSendRemovePayload(t, remote, idAnswered, "/workspace/a")
	val, waitErr := remote.wait(t.Context(), idAnswered, chAnswered)
	if waitErr != nil || string(val) != `{"ok":true}` {
		t.Fatalf("answered wait = (%s, %v), want ok result", val, waitErr)
	}
	if _, closedErr := remote.wait(t.Context(), idUnanswered, chUnanswered); !errors.Is(closedErr, errRemoteClosed) {
		t.Fatalf("unanswered wait err = %v, want errRemoteClosed", closedErr)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, waitErr := remote.wait(ctx, idCanceled, chCanceled); !errors.Is(waitErr, errRemoteClosed) {
		t.Fatalf("wait canceled after EOF = %v, want errRemoteClosed", waitErr)
	}
}

func mustBeginID(t *testing.T, remote *Remote, wantID int64) (int64, chan rpcResult) {
	t.Helper()
	id, ch, err := remote.begin()
	if err != nil || id != wantID {
		t.Fatalf("begin = (%d, %v), want %d", id, err, wantID)
	}
	return id, ch
}

func mustSendRemovePayload(t *testing.T, remote *Remote, id int64, path string) {
	t.Helper()
	params, err := pathParams(path)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := encodeRequest(id, "fs/remove", params)
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := remote.writePayload(t.Context(), payload); writeErr != nil {
		t.Fatalf("writePayload: %v", writeErr)
	}
}

func testRemoteIdleShutdownAndCancel(t *testing.T) {
	t.Parallel()
	tr := newHoldWriteTransport(0, func(id int64, w *io.PipeWriter) {
		if id == 1 {
			_, _ = w.Write([]byte(initReplyLine()))
		}
	})
	remote, err := NewRemote(t.Context(), "box-idle", tr)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	id, ch := mustBeginID(t, remote, 2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, waitErr := remote.wait(ctx, id, ch); !errors.Is(waitErr, context.Canceled) {
		t.Fatalf("canceled wait before idle shutdown = %v, want context.Canceled", waitErr)
	}
	_ = tr.writer.Close()
	select {
	case <-remote.readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("readerDone blocked on empty pending EOF")
	}
	_ = remote.Close()
}
