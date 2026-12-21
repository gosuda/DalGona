package state

import "testing"

func TestFirstWatchRefusalReachesEmptyWindow(t *testing.T) {
	m := newMachine()
	to := ThreadKey{Endpoint: "local", Thread: "build"}
	m.endpoint(to.Endpoint).caps.subscriptions = 1
	OpenView{Window: "a", Thread: ThreadKey{Endpoint: "local", Thread: "draft"}}.apply(m)
	OpenView{Window: "b", Thread: to}.apply(m)
	windows := m.view().Windows()
	if len(windows) != 2 || windows[1].ID != "b" || len(windows[1].Threads) != 0 || windows[1].Refusal.ID == 0 || windows[1].Refusal.Thread != to {
		t.Fatalf("first refusal missing from empty window: %v", windows)
	}
}

func TestOpenRefusalOutlivesNoticesOnlyInRequestingWindow(t *testing.T) {
	m := newMachine()
	from := ThreadKey{Endpoint: "local", Thread: "draft"}
	to := ThreadKey{Endpoint: "local", Thread: "build"}
	m.endpoint(from.Endpoint).caps.subscriptions = 1
	OpenView{Window: "a", Thread: from}.apply(m)
	OpenView{Window: "b", Thread: from}.apply(m)
	OpenView{Window: "b", Thread: to}.apply(m)
	for _, text := range []string{"one", "two", "three", "four", "five"} {
		m.notify(Notice{Text: text})
	}
	windows := m.view().Windows()
	if windows[0].Refusal.ID != 0 || windows[1].Refusal.ID == 0 || windows[1].Refusal.Thread != to {
		t.Fatalf("opening %v in b produced %v", to, windows)
	}
}
