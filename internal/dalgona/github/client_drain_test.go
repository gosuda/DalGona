package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type oversizedBody struct {
	mu        sync.Mutex
	remaining int64
	read      int64
	closed    bool
}

func (b *oversizedBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), b.remaining)
	clear(p[:n])
	b.remaining -= n
	b.read += n
	return int(n), nil
}

func (b *oversizedBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

type bodyTransport func(*http.Request) (*http.Response, error)

func (f bodyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOversizedResponseReadsWithinCap(t *testing.T) {
	for _, policy := range []string{policyReporter, policyBot} {
		t.Run(policy, func(t *testing.T) {
			server := httptest.NewServer(http.NotFoundHandler())
			defer server.Close()
			var bodies []*oversizedBody
			transport := &http.Client{Transport: bodyTransport(func(r *http.Request) (*http.Response, error) {
				body := &oversizedBody{remaining: 64 * botBodyLimit}
				bodies = append(bodies, body)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       body,
					Request:    r,
				}, nil
			})}
			client, err := NewClient(ClientConfig{
				BaseURL:      server.URL,
				Repositories: []Repository{repo()},
				Policy:       policy,
			}, &stubCredential{tokens: []string{"tok"}}, transport)
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			client.sleeper = func(context.Context, time.Duration) error { return nil }
			_, _, err = client.SearchIssues(context.Background(), IssueSearch{Query: "x"})
			if err == nil || !strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("err = %v", err)
			}
			if len(bodies) == 0 {
				t.Fatal("no response")
			}
			requireBodiesDrainedWithinCap(t, bodies, client.bodyLimit())
		})
	}
}

func requireBodiesDrainedWithinCap(t *testing.T, bodies []*oversizedBody, limit int64) {
	t.Helper()
	for _, body := range bodies {
		body.mu.Lock()
		read, closed := body.read, body.closed
		body.mu.Unlock()
		if read > 2*limit {
			t.Fatalf("read %d bytes past cap %d", read, limit)
		}
		if !closed {
			t.Fatal("body not closed")
		}
	}
}
