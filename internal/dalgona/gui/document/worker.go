package document

import (
	"strings"
	"sync"
)

const parseWorkers = 2

var parseSlots = make(chan struct{}, parseWorkers)

type Parsed struct {
	Doc    *Document
	Change Change
	Err    error
}

type Job struct {
	base   *Document
	done   chan struct{}
	stop   chan struct{}
	halt   sync.Once
	result Parsed
}

func Build(header Header, source string, wake func()) (*Document, *Job, error) {
	d, err := New(header, source)
	return d, nil, err
}

func (d *Document) Placeholder() bool { return d.placeholder }

func (d *Document) InFrame(source string, open bool) bool {
	return true
}

func (d *Document) extends(source string) bool {
	return !d.placeholder && d.header.Open && len(source) > len(d.source) && strings.HasPrefix(source, d.source)
}

func (d *Document) Advance(source string, open bool, wake func()) (Parsed, *Job) {
	return d.step(source, open), nil
}

func (d *Document) step(source string, open bool) Parsed {
	var p Parsed
	switch {
	case d.replica != nil:
		p.Err = ErrTyped
	case d.extends(source):
		p.Doc, p.Change, p.Err = d.Append(source[len(d.source):])
	case source != d.source || d.placeholder:
		p.Doc, p.Change, p.Err = d.Replace(source)
	case d.header.Open && !open:
		p.Doc, p.Change, p.Err = d.Close()
	}
	return p
}

func (j *Job) Base() *Document { return j.base }

func (j *Job) Done() <-chan struct{} { return j.done }

func (j *Job) Result() (Parsed, bool) {
	select {
	case <-j.done:
		return j.result, true
	default:
		return Parsed{}, false
	}
}

func (j *Job) Stop() {
	j.halt.Do(func() { close(j.stop) })
}
