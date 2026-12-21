package sprites

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	flysprites "github.com/superfly/sprites-go"

	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
)

func TestStreamReadEOFBeforeWait(t *testing.T) {
	t.Parallel()
	stdin, stdinWriter := io.Pipe()
	stdout, stdoutWriter := io.Pipe()
	stream := &stream{
		input:        stdinWriter,
		output:       stdout,
		outputWriter: stdoutWriter,
		cancel:       func() {},
		done:         make(chan struct{}),
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = stream.Close()
	})
	wait := func() error {
		if _, writeErr := stdoutWriter.Write([]byte("hi\n")); writeErr != nil {
			return writeErr
		}
		return &flysprites.ExitError{Code: 3}
	}
	go stream.await(wait, func() int { return 3 })
	output, readErr := io.ReadAll(stream)
	if readErr != nil {
		t.Fatalf("read output: %v", readErr)
	}
	if string(output) != "hi\n" {
		t.Fatalf("output %q, want %q", output, "hi\n")
	}
	code, waitErr := stream.Wait()
	if waitErr != nil {
		t.Fatalf("wait: %v", waitErr)
	}
	if code != 3 {
		t.Fatalf("exit code %d, want 3", code)
	}
	secondCode, secondErr := stream.Wait()
	if secondErr != nil || secondCode != code {
		t.Fatalf("second Wait() = (%d, %v), want (%d, nil)", secondCode, secondErr, code)
	}
}

func TestConnectStreamOutlivesDialContext(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	serverCtx := t.Context()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sprites/box", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"box"}`))
	})
	mux.HandleFunc("/v1/sprites/box/exec", releasedExecHandler(serverCtx, release))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	svc := newService("token", nil, flysprites.WithBaseURL(srv.URL))
	dialCtx, cancelDial := context.WithCancel(t.Context())
	conn, err := svc.Connect(dialCtx, "box", sandboxsvc.Bridge)
	if err != nil {
		cancelDial()
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cancelDial()
	close(release)
	output, readErr := io.ReadAll(conn)
	if readErr != nil {
		t.Fatalf("read output: %v", readErr)
	}
	if string(output) != "ok" {
		t.Fatalf("output %q, want %q", output, "ok")
	}
	code, waitErr := conn.(*stream).Wait()
	if waitErr != nil {
		t.Fatalf("wait after dial context ended: %v", waitErr)
	}
	if code != 7 {
		t.Fatalf("exit code %d, want 7", code)
	}
}

func TestConnectDisconnectClosesSocketAfterHalfClose(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	disconnected := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sprites/box", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"box"}`))
	})
	handler := func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			disconnected <- err
			return
		}
		defer func() { _ = ws.CloseNow() }()
		disconnected <- serveHalfClose(ctx, ws, r.URL.Path)
	}
	mux.HandleFunc("/v1/sprites/box/control", handler)
	mux.HandleFunc("/v1/sprites/box/exec", handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	svc := newService("token", nil, flysprites.WithBaseURL(srv.URL))
	defer func() { _ = svc.client.Close() }()
	conn, err := svc.Connect(ctx, "box", sandboxsvc.Bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	stream := conn.(*stream)
	checkHalfClose(t, stream)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-disconnected:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("disconnect left the exec socket open")
	}
	select {
	case <-stream.done:
	case <-ctx.Done():
		t.Fatal("disconnect did not end the command")
	}
}

func checkHalfClose(t *testing.T, stream *stream) {
	t.Helper()
	if _, err := stream.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if _, err := io.ReadFull(stream, reply[:]); err != nil || reply[0] != 'y' {
		t.Fatalf("reply after stdin EOF = %q, %v", reply, err)
	}
}

func serveHalfClose(ctx context.Context, ws *websocket.Conn, path string) error {
	kind, data, err := ws.Read(ctx)
	if kind == websocket.MessageText {
		_, data, err = ws.Read(ctx)
	}
	if err != nil || string(data) != "\x00x" {
		return errors.New("missing stdin data")
	}
	_, data, err = ws.Read(ctx)
	if err != nil || string(data) != "\x04" {
		return errors.New("missing stdin EOF")
	}
	if err := ws.Write(ctx, websocket.MessageBinary, []byte{byte(flysprites.StreamStdout), 'y'}); err != nil {
		return err
	}
	if _, _, err := ws.Read(ctx); err == nil {
		return errors.New("disconnect wrote another frame instead of closing the socket")
	}
	if path != "/v1/sprites/box/exec" {
		return errors.New("bridge used a pooled control socket")
	}
	return ctx.Err()
}

func releasedExecHandler(serverCtx context.Context, release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		select {
		case <-release:
		case <-serverCtx.Done():
			return
		}
		if ws.Write(serverCtx, websocket.MessageBinary, []byte{byte(flysprites.StreamStdout), 'o', 'k'}) != nil {
			return
		}
		if ws.Write(serverCtx, websocket.MessageBinary, []byte{byte(flysprites.StreamExit), 7}) != nil {
			return
		}
		for {
			if _, _, err := ws.Read(serverCtx); err != nil {
				return
			}
		}
	}
}

func controlReleaseHandler(ctx context.Context, released chan<- string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
		if ws.Write(ctx, websocket.MessageText, []byte(`{"type":"ready"}`)) != nil {
			return
		}
		var msg struct {
			Type string `json:"type"`
		}
		if wsjson.Read(ctx, ws, &msg) == nil {
			released <- msg.Type
		}
	}
}

func TestCanceledSuccessfulStartReleasesControl(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	released := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/sprites/box/control", controlReleaseHandler(ctx, released))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := flysprites.New("token", flysprites.WithBaseURL(srv.URL))
	defer func() { _ = client.Close() }()
	dialCtx, cancelDial := context.WithCancel(ctx)
	defer cancelDial()
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	cmd := client.Sprite("box").CommandContext(runCtx, "true")
	ready := make(chan struct{})
	cmd.TextMessageHandler = func([]byte) {
		close(ready)
		<-ctx.Done()
	}
	start := func() error {
		if err := cmd.Start(); err != nil {
			return err
		}
		select {
		case <-ready:
			cancelDial()
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := startCommand(dialCtx, cancelRun, start, cmd.Wait); !errors.Is(err, context.Canceled) {
		t.Fatalf("start error %v, want context.Canceled", err)
	}
	select {
	case typ := <-released:
		if typ != "release" {
			t.Fatalf("control message %q, want release", typ)
		}
	case <-ctx.Done():
		t.Fatal("canceled command did not release its control connection")
	}
}

func TestConnectStartEndsWithDialContext(t *testing.T) {
	t.Parallel()
	reached := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sprites/box", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"box"}`))
	})
	mux.HandleFunc("/v1/sprites/box/exec", func(_ http.ResponseWriter, _ *http.Request) {
		close(reached)
		<-t.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	svc := newService("token", nil, flysprites.WithBaseURL(srv.URL))
	dialCtx, cancelDial := context.WithCancel(t.Context())
	t.Cleanup(cancelDial)
	go func() {
		select {
		case <-reached:
			cancelDial()
		case <-dialCtx.Done():
		}
	}()
	conn, err := svc.Connect(dialCtx, "box", sandboxsvc.Bridge)
	if err == nil {
		_ = conn.Close()
		t.Fatal("connect succeeded after dial context ended")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("connect error %v, want context.Canceled", err)
	}
}
