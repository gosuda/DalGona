package daemon

import (
	"bufio"
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"testing"
)

type lspDocumentWire struct{ bytes.Buffer }

func (*lspDocumentWire) Close() error { return nil }

func TestLSPDocumentRetriesFailedNotification(t *testing.T) {
	const uri = "file:///workspace/main.go"
	wire := new(lspDocumentWire)
	s := &lspSession{stdin: wire, openDocs: make(map[string]*lspOpenDoc)}
	for i, method := range []string{"textDocument/didOpen", "textDocument/didChange"} {
		text := []string{"package main", "package other"}[i]
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := s.syncDocument(ctx, "/workspace/main.go", uri, "go", text); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: expected cancellation, got %v", method, err)
		}
		if err := s.syncDocument(t.Context(), "/workspace/main.go", uri, "go", text); err != nil {
			t.Fatal(err)
		}
		frame, err := readLSPFrame(bufio.NewReader(wire))
		if err != nil {
			t.Fatalf("missing retry for %s: %v", method, err)
		}
		var msg struct {
			Method string `json:"method"`
			Params struct {
				Document struct {
					Version int `json:"version"`
				} `json:"textDocument"`
			} `json:"params"`
		}
		if err := json.Unmarshal(frame, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Method != method || msg.Params.Document.Version != i+1 {
			t.Fatalf("want %s version %d, got %s", method, i+1, frame)
		}
	}
}
