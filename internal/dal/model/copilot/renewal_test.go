package copilot_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

func numberedSessions(issued *atomic.Int32, limit int32) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		number := issued.Add(1)
		if number > limit {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `{"token":"cop-%d","expires_at":%d}`, number, time.Now().Add(time.Hour).Unix())
	}
}

var userTurn = []model.Message{{Role: "user", Text: "hi"}}

func TestRefusedSessionTokenIsExchangedOnce(t *testing.T) {
	const callers = 3
	var issued, stale atomic.Int32
	together, renewed := make(chan struct{}), make(chan struct{})
	renew := sync.OnceFunc(func() { close(renewed) })
	server := newBackend(t, routes{
		exchange: numberedSessions(&issued, callers+1),
		chat: func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer cop-1" {
				renew()
				streamReply(w, r)
				return
			}
			number := stale.Add(1)
			if number == callers {
				close(together)
			}
			<-together
			if number == callers {
				<-renewed
			}
			w.WriteHeader(http.StatusUnauthorized)
		},
	})
	var retries atomic.Int32
	provider := newProvider(server, &retries)

	var asked sync.WaitGroup
	for range callers {
		asked.Go(func() {
			defer renew()
			if text, events := ask(t, provider, userTurn); text != "hi" {
				t.Errorf("answer = %q, events = %v", text, events)
			}
		})
	}
	asked.Wait()

	if issued.Load() != 2 || len(server.on("/chat/completions")) != 2*callers {
		t.Fatalf("exchanges = %d, requests = %d, want 2 and %d", issued.Load(), len(server.on("/chat/completions")), 2*callers)
	}
}

func TestRefusedSessionTokenIsNotRenewedTwice(t *testing.T) {
	cases := map[string]struct {
		sessions int32
		requests int
		failure  string
	}{
		"the new token is refused too":   {sessions: 2, requests: 2, failure: "401"},
		"the exchange refuses the login": {sessions: 1, requests: 1, failure: "token exchange rejected the credential"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var issued atomic.Int32
			server := newBackend(t, routes{exchange: numberedSessions(&issued, tc.sessions), chat: refuse(http.StatusUnauthorized, "")})
			var retries atomic.Int32

			_, events := ask(t, newProvider(server, &retries), userTurn)

			failure, ok := events[len(events)-1].(model.Error)
			if !ok || !strings.Contains(failure.Err.Error(), tc.failure) {
				t.Fatalf("last event = %v, want %q", events[len(events)-1], tc.failure)
			}
			if issued.Load() != 2 || len(server.on("/chat/completions")) != tc.requests {
				t.Fatalf("exchanges = %d, requests = %d, want 2 and %d", issued.Load(), len(server.on("/chat/completions")), tc.requests)
			}
		})
	}
}

func failingAfterFirst(issued *atomic.Int32, status int) http.HandlerFunc {
	grant := numberedSessions(issued, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		if issued.Load() == 0 {
			grant(w, r)
			return
		}
		issued.Add(1)
		w.WriteHeader(status)
	}
}

func refuseTogether(callers int32) http.HandlerFunc {
	var arrived atomic.Int32
	together := make(chan struct{})
	return func(w http.ResponseWriter, _ *http.Request) {
		if arrived.Add(1) == callers {
			close(together)
		}
		<-together
		w.WriteHeader(http.StatusUnauthorized)
	}
}

func wantExchangeFailure(t *testing.T, events []model.Event) {
	t.Helper()
	if failure, ok := events[len(events)-1].(model.Error); !ok || !strings.Contains(failure.Err.Error(), "token exchange") {
		t.Errorf("last event = %v, want the exchange failure", events[len(events)-1])
	}
}

func checkSharedExchangeFailure(t *testing.T, status int) {
	t.Helper()
	const callers = 4
	var issued, retries atomic.Int32
	server := newBackend(t, routes{exchange: failingAfterFirst(&issued, status), chat: refuseTogether(callers)})
	provider := newProvider(server, &retries)

	var asked sync.WaitGroup
	for range callers {
		asked.Go(func() {
			_, events := ask(t, provider, userTurn)
			wantExchangeFailure(t, events)
		})
	}
	asked.Wait()
	if got := issued.Load(); got != 2 {
		t.Fatalf("exchanges = %d, want 2", got)
	}
	ask(t, provider, userTurn)
	if got := issued.Load(); got != 3 {
		t.Fatalf("exchanges after a later request = %d, want 3", got)
	}
}

func TestAFailedExchangeIsSharedByTheRefusedRequests(t *testing.T) {
	for name, status := range map[string]int{"the exchange refuses": http.StatusUnauthorized, "the exchange is down": http.StatusInternalServerError} {
		t.Run(name, func(t *testing.T) { checkSharedExchangeFailure(t, status) })
	}
}

func TestAnExpiredExchangeReplyIsNotSent(t *testing.T) {
	server := newBackend(t, routes{exchange: func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"token":"cop-old","expires_at":%d}`, time.Now().Add(-time.Second).Unix())
	}})
	var retries atomic.Int32

	_, events := ask(t, newProvider(server, &retries), userTurn)

	failure, ok := events[len(events)-1].(model.Error)
	if !ok || !strings.Contains(failure.Err.Error(), "already expired") || len(server.on("/chat/completions")) != 0 {
		t.Fatalf("last event = %v, requests = %d, want no request", events[len(events)-1], len(server.on("/chat/completions")))
	}
}

func TestModelListRenewsARefusedSessionToken(t *testing.T) {
	var issued atomic.Int32
	server := newBackend(t, routes{
		exchange: numberedSessions(&issued, 2),
		models: func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "Bearer cop-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-4.1","model_picker_enabled":true}]}`)
		},
	})
	var retries atomic.Int32

	models, err := newProvider(server, &retries).Models(t.Context())

	if err != nil || len(models) != 1 || issued.Load() != 2 {
		t.Fatalf("models = %v, err = %v, exchanges = %d", models, err, issued.Load())
	}
}
