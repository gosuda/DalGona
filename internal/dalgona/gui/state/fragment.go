package state

import (
	"errors"
	"fmt"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var errFragment = errors.New("document fragment transaction is out of order")

type fragments struct {
	open        bool
	thread      string
	item        string
	generation  string
	dialect     int
	transaction string
	method      string
	index       int
	count       int
	total       int
	payload     []byte
}

func (f *fragments) Reset() {
	*f = fragments{}
}

func (f *fragments) Pending() bool {
	return f.open
}

type fragmentResult struct {
	Payload []byte
	Method  string
	Done    bool
}

func (f *fragments) Add(fr rpc.DocumentFragment) (fragmentResult, error) {
	if verr := validateFragment(fr); verr != nil {
		f.Reset()
		return fragmentResult{}, verr
	}
	if !f.open {
		if fr.Index != 0 {
			return fragmentResult{}, fmt.Errorf("%w: first index %d", errFragment, fr.Index)
		}
		f.begin(fr)
	} else if !f.sameTransaction(fr) {
		f.Reset()
		return fragmentResult{}, fmt.Errorf("%w: transaction changed at index %d", errFragment, fr.Index)
	}
	if fr.Index != f.index {
		f.Reset()
		return fragmentResult{}, fmt.Errorf("%w: index %d after %d", errFragment, fr.Index, f.index)
	}
	f.payload = append(f.payload, fr.Payload...)
	f.index++
	if len(f.payload) > f.total {
		f.Reset()
		return fragmentResult{}, fmt.Errorf("%w: payload exceeds total %d", errFragment, f.total)
	}
	if f.index < f.count {
		return fragmentResult{}, nil
	}
	if len(f.payload) != f.total {
		f.Reset()
		return fragmentResult{}, fmt.Errorf("%w: payload %d of total %d", errFragment, len(f.payload), f.total)
	}
	result := fragmentResult{Payload: f.payload, Method: f.method, Done: true}
	f.Reset()
	return result, nil
}

func validateFragment(fr rpc.DocumentFragment) error {
	if err := checkFragmentSchema(fr); err != nil {
		return err
	}
	if err := checkFragmentRange(fr); err != nil {
		return err
	}
	return checkFragmentMethod(fr)
}

func checkFragmentSchema(fr rpc.DocumentFragment) error {
	if fr.SchemaVersion != rpc.DocumentSchemaVersion || fr.DialectRevision != marksani.DialectRevision {
		return fmt.Errorf("%w: schema %d dialect %d", errFragment, fr.SchemaVersion, fr.DialectRevision)
	}
	return nil
}

func checkFragmentRange(fr rpc.DocumentFragment) error {
	if fr.Count < 1 || fr.Index < 0 || fr.Index >= fr.Count || fr.Total < 1 || fr.Total > rpc.DocumentTransactionLimit {
		return fmt.Errorf("%w: index %d of %d total %d", errFragment, fr.Index, fr.Count, fr.Total)
	}
	return nil
}

func checkFragmentMethod(fr rpc.DocumentFragment) error {
	if fr.Method != rpc.MethodDocumentPatch && fr.Method != rpc.MethodDocumentSnapshot {
		return fmt.Errorf("%w: method %q", errFragment, fr.Method)
	}
	return nil
}

func (f *fragments) begin(fr rpc.DocumentFragment) {
	f.open = true
	f.thread, f.item, f.generation = fr.ThreadID, fr.ItemID, fr.Generation
	f.dialect = fr.DialectRevision
	f.transaction, f.method = fr.Transaction, fr.Method
	f.count, f.total = fr.Count, fr.Total
}

func (f *fragments) sameTransaction(fr rpc.DocumentFragment) bool {
	return fr.ThreadID == f.thread && fr.ItemID == f.item && fr.Generation == f.generation &&
		fr.DialectRevision == f.dialect && fr.Transaction == f.transaction && fr.Method == f.method &&
		fr.Count == f.count && fr.Total == f.total
}
