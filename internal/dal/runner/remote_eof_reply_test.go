package runner

import (
	"context"
	"encoding/json/jsontext"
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

func writeInitReply(id int64, w *io.PipeWriter) bool {
	if id != 1 {
		return false
	}
	_, _ = w.Write([]byte(initReplyLine()))
	return true
}

func newEOFReplyRemote(t *testing.T, name, reply string) (*Remote, *holdWriteUntilEOFTransport) {
	t.Helper()
	tr := newHoldWriteTransport(2, func(id int64, w *io.PipeWriter) {
		if writeInitReply(id, w) {
			return
		}
		if id == 2 {
			_, _ = w.Write([]byte(reply))
			_ = w.Close()
		}
	})
	remote, err := NewRemote(t.Context(), name, tr)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	tr.waitReader = remote.readerDone
	t.Cleanup(func() { _ = remote.Close() })
	return remote, tr
}

func TestRemoteDeliversDecodedReplyWhenEOFFollowsImmediately(t *testing.T) {
	t.Parallel()
	t.Run("success reply before EOF", func(t *testing.T) {
		t.Parallel()
		remote, _ := newEOFReplyRemote(t, "box-eof-ok", `{"jsonrpc":"2.0","id":2,"result":{}}`+"\n")
		if err := remote.Remove(t.Context(), "/workspace/file.txt"); err != nil {
			t.Fatalf("Remove error = %v, want decoded nil success", err)
		}
	})

	t.Run("typed remote error before EOF", func(t *testing.T) {
		t.Parallel()
		reply := `{"jsonrpc":"2.0","id":2,"error":{"code":-32002,"message":"file does not exist"}}` + "\n"
		remote, _ := newEOFReplyRemote(t, "box-eof-err", reply)
		if err := remote.Remove(t.Context(), "/workspace/missing.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Remove error = %v, want fs.ErrNotExist", err)
		}
	})
}

type answeredPairRemote struct {
	remote       *Remote
	answeredID   int64
	answeredCh   chan rpcResult
	unansweredID int64
	unansweredCh chan rpcResult
	ready        chan struct{}
}

func newAnsweredPairRemote(t *testing.T) answeredPairRemote {
	t.Helper()
	ready := make(chan struct{})
	tr := newHoldWriteTransport(2, func(id int64, w *io.PipeWriter) {
		if writeInitReply(id, w) {
			return
		}
		if id == 2 {
			<-ready
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` + "\n"))
			_ = w.Close()
		}
	})
	remote, err := NewRemote(t.Context(), "box-pair", tr)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	tr.waitReader = remote.readerDone
	t.Cleanup(func() { _ = remote.Close() })
	answeredID, answeredCh, err := remote.begin()
	if err != nil || answeredID != 2 {
		t.Fatalf("begin answered = (%d, %v)", answeredID, err)
	}
	unansweredID, unansweredCh, err := remote.begin()
	if err != nil || unansweredID != 3 {
		t.Fatalf("begin unanswered = (%d, %v)", unansweredID, err)
	}
	return answeredPairRemote{
		remote: remote, answeredID: answeredID, answeredCh: answeredCh,
		unansweredID: unansweredID, unansweredCh: unansweredCh, ready: ready,
	}
}

func writeRemovePayload(t *testing.T, remote *Remote, id int64) {
	t.Helper()
	params, err := pathParams("/workspace/a")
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

func testAnsweredAndUnansweredEOF(t *testing.T) {
	t.Helper()
	pair := newAnsweredPairRemote(t)
	close(pair.ready)
	writeRemovePayload(t, pair.remote, pair.answeredID)
	val, err := pair.remote.wait(t.Context(), pair.answeredID, pair.answeredCh)
	if err != nil || string(val) != `{"ok":true}` {
		t.Fatalf("answered wait = (%s, %v), want ok result", val, err)
	}
	if _, err2 := pair.remote.wait(t.Context(), pair.unansweredID, pair.unansweredCh); !errors.Is(err2, errRemoteClosed) {
		t.Fatalf("unanswered wait err = %v, want errRemoteClosed", err2)
	}
}

func testEmptyPendingEOFShutdown(t *testing.T) {
	t.Helper()
	tr := newHoldWriteTransport(0, func(id int64, w *io.PipeWriter) {
		writeInitReply(id, w)
	})
	remote, err := NewRemote(t.Context(), "box-idle", tr)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	_ = tr.writer.Close()
	select {
	case <-remote.readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("readerDone blocked on empty pending EOF")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ch := make(chan rpcResult, 1)
	if _, err := remote.wait(ctx, 99, ch); !errors.Is(err, context.Canceled) && !errors.Is(err, errRemoteClosed) {
		t.Fatalf("canceled wait during shutdown err = %v, want Canceled or errRemoteClosed", err)
	}
	_ = jsontext.Value(nil)
	_ = remote.Close()
}

func TestRemoteSettlesUnansweredIDsOnEOFAndCoversIdleShutdown(t *testing.T) {
	t.Parallel()
	t.Run("answered ID gets reply while unanswered ID gets close error", func(t *testing.T) {
		t.Parallel()
		testAnsweredAndUnansweredEOF(t)
	})
	t.Run("empty pending map and caller cancellation during shutdown", func(t *testing.T) {
		t.Parallel()
		testEmptyPendingEOFShutdown(t)
	})
}
