package state

import "slices"

type turnLedger struct {
	seen    bool
	active  string
	advance uint64
}

func (l *turnLedger) arrive(e envelope, shown string, reopening bool) {
	note, err := decode[turnNote](e.params)
	id := note.Turn.ID
	switch {
	case err != nil:
		*l = turnLedger{}
	case e.method == methodTurnStarted:
		*l = turnLedger{seen: true, active: id}
	case l.ignoresCompletion(id, shown, reopening):
	default:
		*l = turnLedger{seen: true}
		if note.Turn.Status == turnCompleted {
			l.advance = e.first
		}
	}
}

func (ts *threadState) current() bool {
	started := func(e envelope) bool { return e.method == methodTurnStarted }
	return ts.proj != nil && (ts.cut.phase == cutKnown || ts.cut.prior) && !slices.ContainsFunc(ts.queue, started)
}

func (ts *threadState) shownTurn() string {
	if ts.proj == nil {
		return ""
	}
	return ts.proj.activeTurn
}

func (l *turnLedger) ignoresCompletion(id, shown string, reopening bool) bool {
	if l.seen && l.active == "" {
		return true
	}
	if l.active != "" && id != l.active {
		return true
	}
	if l.active == "" && id != shown && !reopening {
		return true
	}
	return id == ""
}
