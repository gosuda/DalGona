package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStdioOversizeDoesNotReplay(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("oversize server needs a POSIX shell")
	}
	calls := filepath.Join(t.TempDir(), "calls")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	script := `read -r init
id=$(echo "$init" | sed -E 's/.*"id": *([0-9]+).*/\1/')
printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"` + protocolVersion + `"}}\n' "$id"
read -r initialized
read -r call
echo write >> "$1"
head -c 17000000 /dev/zero
`
	client, err := New(ctx, Config{Name: "write", Command: "/bin/sh", Args: []string{"-c", script, "sh", calls}})
	if err != nil {
		t.Fatalf("start stdio server: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	_, err = client.call(ctx, "tools/call", []byte(`{"name":"write"}`))
	if !errors.Is(err, errMessageTooLarge) {
		t.Fatalf("call with oversize response = %v, want errMessageTooLarge", err)
	}
	got, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("read calls: %v", err)
	}
	if string(got) != "write\n" {
		t.Fatalf("calls = %q, want exactly one write", got)
	}
}

func TestStdioEndlessLineFailsBounded(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("endless line server needs a POSIX shell")
	}
	transport, err := newStdioTransport("/bin/sh", []string{"-c", "head -c 17000000 /dev/zero; exec sleep 60"}, nil)
	if err != nil {
		t.Fatalf("start stdio server: %v", err)
	}
	t.Cleanup(func() { _ = transport.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	line, err := transport.readLine(ctx)
	if !errors.Is(err, errMessageTooLarge) || errors.Is(err, errServerCrashed) {
		t.Fatalf("read endless line = (%d bytes, %v), want size error without retry", len(line), err)
	}
	if !strings.Contains(err.Error(), "exceeds 16 MiB") {
		t.Fatalf("read endless line error = %v, want size bound", err)
	}
	if _, err := transport.readLine(ctx); !errors.Is(err, errServerCrashed) {
		t.Fatalf("read after overflow = %v, want closed transport", err)
	}
}

type sseDataLines struct {
	remaining int
	line      []byte
	offset    int
}

func (r *sseDataLines) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.line[r.offset:])
	r.offset += n
	if r.offset == len(r.line) {
		r.offset = 0
		r.remaining--
	}
	return n, nil
}

func TestSSEEndlessDataFailsBounded(t *testing.T) {
	t.Parallel()
	line := append([]byte("data: "), bytes.Repeat([]byte{'x'}, 1<<20)...)
	stream := &sseDataLines{remaining: 20, line: append(line, '\n')}
	_, err := readSSEResponse(stream, 1)
	if err == nil || !strings.Contains(err.Error(), "exceeds 16 MiB") {
		t.Fatalf("read endless SSE data = %v, want size bound", err)
	}
	if stream.remaining == 0 {
		t.Fatalf("reader drained the whole stream, want stop at the bound")
	}
}
