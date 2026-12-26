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

func TestRemoteDeliversDecodedReplyWhenEOFFollowsImmediately(t *testing.T) {
	t.Parallel()
	t.Run("success reply before EOF", func(t *testing.T) {
		t.Parallel()
		tr := newHoldWriteTransport(2, func(id int64, w *io.PipeWriter) {
			if id == 1 {
				_, _ = w.Write([]byte(initReplyLine()))
				return
			}
			if id == 2 {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{}}` + "\n"))
				_ = w.Close()
			}
		})
		remote, err := NewRemote(t.Context(), "box-eof-ok", tr)
		if err != nil {
			t.Fatalf("NewRemote: %v", err)
		}
		tr.waitReader = remote.readerDone
		defer func() { _ = remote.Close() }()

		if err := remote.Remove(t.Context(), "/workspace/file.txt"); err != nil {
			t.Fatalf("Remove error = %v, want decoded nil success", err)
		}
	})

	t.Run("typed remote error before EOF", func(t *testing.T) {
		t.Parallel()
		tr := newHoldWriteTransport(2, func(id int64, w *io.PipeWriter) {
			if id == 1 {
				_, _ = w.Write([]byte(initReplyLine()))
				return
			}
			if id == 2 {
				reply := `{"jsonrpc":"2.0","id":2,"error":{"code":-32002,"message":"file does not exist"}}` + "\n"
				_, _ = w.Write([]byte(reply))
				_ = w.Close()
			}
		})
		remote, err := NewRemote(t.Context(), "box-eof-err", tr)
		if err != nil {
			t.Fatalf("NewRemote: %v", err)
		}
		tr.waitReader = remote.readerDone
		defer func() { _ = remote.Close() }()

		if err := remote.Remove(t.Context(), "/workspace/missing.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Remove error = %v, want fs.ErrNotExist", err)
		}
	})
}

func TestRemoteSettlesUnansweredIDsOnEOFAndCoversIdleShutdown(t *testing.T) {
	t.Parallel()
	t.Run("answered ID gets reply while unanswered ID gets close error", func(t *testing.T) {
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
		remote, err := NewRemote(t.Context(), "box-pair", tr)
		if err != nil {
			t.Fatalf("NewRemote: %v", err)
		}
		tr.waitReader = remote.readerDone
		defer func() { _ = remote.Close() }()

		idAnswered, chAnswered, err := remote.begin()
		if err != nil || idAnswered != 2 {
			t.Fatalf("begin answered = (%d, %v)", idAnswered, err)
		}
		idUnanswered, chUnanswered, err := remote.begin()
		if err != nil || idUnanswered != 3 {
			t.Fatalf("begin unanswered = (%d, %v)", idUnanswered, err)
		}
		close(unansweredReady)

		params, err := pathParams("/workspace/a")
		if err != nil {
			t.Fatal(err)
		}
		payload, err := encodeRequest(idAnswered, "fs/remove", params)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.writePayload(t.Context(), payload); err != nil {
			t.Fatalf("writePayload: %v", err)
		}
		val, err := remote.wait(t.Context(), idAnswered, chAnswered)
		if err != nil || string(val) != `{"ok":true}` {
			t.Fatalf("answered wait = (%s, %v), want ok result", val, err)
		}
		if _, err2 := remote.wait(t.Context(), idUnanswered, chUnanswered); !errors.Is(err2, errRemoteClosed) {
			t.Fatalf("unanswered wait err = %v, want errRemoteClosed", err2)
		}
	})

	t.Run("empty pending map and caller cancellation during shutdown", func(t *testing.T) {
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
	})
}
