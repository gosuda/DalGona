package figurenomnoml

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
	"github.com/gosuda/dalgona/internal/figureassets"

	"modernc.org/quickjs"
)

type Failure = svgrender.Failure

const (
	FailureInvalid   = svgrender.FailureInvalid
	FailureForbidden = svgrender.FailureForbidden
	FailureLimit     = svgrender.FailureLimit
	FailureTimeout   = svgrender.FailureTimeout
	FailureCancelled = svgrender.FailureCancelled
	FailureEngine    = svgrender.FailureEngine
)

const (
	HeapLimit    = 128 << 20
	StackSlots   = 2048
	NodeLimit    = 1000
	EdgeLimit    = 2000
	measureLimit = svgrender.CoordinateLimit
)

var verifyEngines = sync.OnceValue(func() error {
	if err := figureassets.Verify(); err != nil {
		return fail(svgrender.FailureEngine, "nomnoml engine assets failed verification: %v", err)
	}
	return nil
})

type Theme struct {
	Stroke string
	Fill   string
	Tone   string
}

type Result struct {
	SVG          []byte
	Nodes, Edges int
}

type Engine struct {
	mu    sync.Mutex
	vm    *quickjs.VM
	faces *svgrender.TextFaces
}

func NewEngine(ctx context.Context, faces *svgrender.TextFaces) (*Engine, error) {
	vm, err := newVM(ctx, faces)
	if err != nil {
		return nil, err
	}
	return &Engine{vm: vm, faces: faces}, nil
}

func (e *Engine) Render(ctx context.Context, source string, theme Theme) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer func() {
		if p := recover(); p != nil {
			e.dropVM()
			panic(p)
		}
	}()
	if e.vm == nil {
		vm, err := newVM(ctx, e.faces)
		if err != nil {
			return Result{}, err
		}
		e.vm = vm
	}
	themed, themeLines, err := prepare(source, theme)
	if err != nil {
		return Result{}, err
	}
	result, err := renderOnVM(ctx, e.vm, themed, themeLines)
	if err != nil {
		if failure := svgrender.FailureOf(err); failure != nil && (failure.Code == svgrender.FailureTimeout || failure.Code == svgrender.FailureCancelled) {
			e.dropVM()
		}
		return Result{}, err
	}
	return result, nil
}

func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vm == nil {
		return nil
	}
	err := e.vm.Close()
	e.vm = nil
	if err != nil {
		return fail(svgrender.FailureEngine, "nomnoml engine failed to close: %v", err)
	}
	return nil
}

func (e *Engine) dropVM() {
	if e.vm == nil {
		return
	}
	vm := e.vm
	e.vm = nil
	_ = vm.Close()
}

func Render(ctx context.Context, faces *svgrender.TextFaces, source string, theme Theme) (Result, error) {
	themed, themeLines, err := prepare(source, theme)
	if err != nil {
		return Result{}, err
	}
	return renderThemed(ctx, faces, themed, themeLines)
}

func prepare(source string, theme Theme) (string, int, error) {
	if err := refuseImports(source); err != nil {
		return "", 0, err
	}
	if len(source) > svgrender.SourceLimit {
		return "", 0, fail(svgrender.FailureLimit, "nomnoml source has %d bytes; the limit is %d", len(source), svgrender.SourceLimit)
	}
	themed, themeLines := themedSource(source, theme)
	return themed, themeLines, nil
}

func Count(ctx context.Context, faces *svgrender.TextFaces, source string, theme Theme) (int, int, error) {
	themed, themeLines, err := prepare(source, theme)
	if err != nil {
		return 0, 0, err
	}
	nodes, edges, err := withVM(ctx, faces, func(vm *quickjs.VM) (int, int, error) {
		return graphCounts(ctx, vm, themed)
	})
	if err != nil {
		return 0, 0, shiftFailure(err, themeLines)
	}
	return nodes, edges, nil
}

func renderThemed(ctx context.Context, faces *svgrender.TextFaces, themed string, themeLines int) (Result, error) {
	var result Result
	err := withVMRun(ctx, faces, func(vm *quickjs.VM) error {
		var err error
		result, err = renderOnVM(ctx, vm, themed, themeLines)
		return err
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func renderOnVM(ctx context.Context, vm *quickjs.VM, themed string, themeLines int) (Result, error) {
	nodes, edges, err := graphCounts(ctx, vm, themed)
	if err != nil {
		return Result{}, shiftFailure(err, themeLines)
	}
	svg, err := renderSVG(ctx, vm, themed)
	if err != nil {
		return Result{}, shiftFailure(err, themeLines)
	}
	return Result{SVG: svg, Nodes: nodes, Edges: edges}, nil
}

func renderSVG(ctx context.Context, vm *quickjs.VM, themed string) ([]byte, error) {
	out, err := callScript(ctx, vm, "__render", themed)
	if err != nil {
		return nil, err
	}
	svg, ok := out.(string)
	if !ok {
		return nil, fail(svgrender.FailureEngine, "nomnoml returned %T instead of SVG text", out)
	}
	if len(svg) > svgrender.EngineOutputLimit {
		return nil, fail(svgrender.FailureLimit, "nomnoml SVG has %d bytes; the limit is %d", len(svg), svgrender.EngineOutputLimit)
	}
	return []byte(svg), nil
}

func graphCounts(ctx context.Context, vm *quickjs.VM, themed string) (int, int, error) {
	out, err := callScript(ctx, vm, "__graph", themed)
	if err != nil {
		return 0, 0, err
	}
	counts, ok := out.(string)
	nodes, edges := 0, 0
	n, scanErr := fmt.Sscanf(counts, "%d %d", &nodes, &edges)
	if !ok || scanErr != nil || n != 2 {
		return 0, 0, fail(svgrender.FailureEngine, "nomnoml engine returned a malformed graph size")
	}
	if nodes > NodeLimit || edges > EdgeLimit {
		return 0, 0, fail(svgrender.FailureLimit, "figure has %d nodes and %d edges; the limit is %d nodes and %d edges", nodes, edges, NodeLimit, EdgeLimit)
	}
	return nodes, edges, nil
}

func withVM(ctx context.Context, faces *svgrender.TextFaces, fn func(vm *quickjs.VM) (int, int, error)) (int, int, error) {
	var nodes, edges int
	err := withVMRun(ctx, faces, func(vm *quickjs.VM) error {
		var err error
		nodes, edges, err = fn(vm)
		return err
	})
	return nodes, edges, err
}

func withVMRun(ctx context.Context, faces *svgrender.TextFaces, fn func(vm *quickjs.VM) error) error {
	if err := contextFailure(ctx); err != nil {
		return err
	}
	vm, err := newVM(ctx, faces)
	if err != nil {
		return err
	}
	runErr := fn(vm)
	closeErr := vm.Close()
	if runErr != nil {
		return runErr
	}
	if closeErr != nil {
		return fail(svgrender.FailureEngine, "nomnoml engine failed to close: %v", closeErr)
	}
	return nil
}

func contextFailure(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			err = context.DeadlineExceeded
		} else {
			return nil
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fail(svgrender.FailureTimeout, "nomnoml engine stopped at its deadline")
	}
	return fail(svgrender.FailureCancelled, "nomnoml engine was cancelled: %v", err)
}

func watchInterrupt(ctx context.Context, vm *quickjs.VM) func() {
	if ctx.Done() == nil {
		return func() {}
	}
	stopAfter := context.AfterFunc(ctx, vm.Interrupt)
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if ctx.Err() != nil {
					vm.Interrupt()
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			stopAfter()
			close(done)
		})
	}
}

func armDeadline(ctx context.Context, vm *quickjs.VM) (func(), error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return func() {}, nil
	}
	d := time.Until(deadline)
	if d < time.Millisecond {
		d = time.Millisecond
	}
	if err := vm.SetEvalTimeout(d); err != nil {
		return func() {}, err
	}
	return func() {
		_ = vm.SetEvalTimeout(0)
	}, nil
}

func newVM(ctx context.Context, faces *svgrender.TextFaces) (*quickjs.VM, error) {
	if faces == nil {
		return nil, fail(svgrender.FailureEngine, "nomnoml text measurement received no faces")
	}
	if err := verifyEngines(); err != nil {
		return nil, err
	}
	vm, err := quickjs.NewVM()
	if err != nil {
		return nil, fail(svgrender.FailureEngine, "nomnoml engine runtime failed to start: %v", err)
	}
	vm.SetMemoryLimit(HeapLimit)
	vm.SetMaxStackSize(StackSlots)
	stop := watchInterrupt(ctx, vm)
	defer stop()
	disarm, err := armDeadline(ctx, vm)
	if err != nil {
		return nil, closeFailure(vm, fail(svgrender.FailureEngine, "nomnoml engine deadline failed to arm: %v", err))
	}
	defer disarm()
	if _, err := vm.Eval(scriptPrelude, quickjs.EvalGlobal); err != nil {
		return nil, closeFailure(vm, fail(svgrender.FailureEngine, "nomnoml engine prelude failed: %v", err))
	}
	if err := registerMeasure(vm, faces); err != nil {
		return nil, closeFailure(vm, fail(svgrender.FailureEngine, "nomnoml text measurement failed to start: %v", err))
	}
	if err := loadEngine(ctx, vm); err != nil {
		return nil, err
	}
	if ctxErr := contextFailure(ctx); ctxErr != nil {
		_ = vm.Close()
		return nil, ctxErr
	}
	return vm, nil
}

func closeFailure(vm *quickjs.VM, failure *svgrender.Failure) *svgrender.Failure {
	if err := vm.Close(); err != nil {
		failure.Message += "; closing the nomnoml engine also failed: " + err.Error()
	}
	return failure
}

func loadEngine(ctx context.Context, vm *quickjs.VM) error {
	if err := contextFailure(ctx); err != nil {
		_ = vm.Close()
		return err
	}
	graphre, err := figureassets.Read("graphre/graphre.js")
	if err != nil {
		return closeFailure(vm, fail(svgrender.FailureEngine, "nomnoml engine is missing graphre: %v", err))
	}
	nomnoml, err := figureassets.Read("nomnoml/nomnoml.js")
	if err != nil {
		return closeFailure(vm, fail(svgrender.FailureEngine, "nomnoml engine is missing nomnoml: %v", err))
	}
	var src strings.Builder
	src.WriteString("var module = { exports: {} }; var exports = module.exports; var __deps = {};\nfunction require(name) { if (!(name in __deps)) { throw new Error('module ' + name + ' is not vendored'); } return __deps[name]; }\n")
	src.Write(graphre)
	src.WriteString("\n__deps.graphre = module.exports; module = { exports: {} }; exports = module.exports;\n")
	src.Write(nomnoml)
	src.WriteString(nomnomlEntry)
	if _, err := vm.Eval(src.String(), quickjs.EvalGlobal); err != nil {
		if ctxErr := contextFailure(ctx); ctxErr != nil {
			_ = vm.Close()
			return ctxErr
		}
		return closeFailure(vm, fail(svgrender.FailureEngine, "nomnoml engine failed to load: %v", err))
	}
	return nil
}

const measureFunction = "__measureText"

func registerMeasure(vm *quickjs.VM, faces *svgrender.TextFaces) error {
	return vm.RegisterHostFunc(measureFunction, func(args []any) (any, error) {
		m, err := parseMeasure(args)
		if err != nil {
			return nil, err
		}
		if !(m.size > 0 && m.size <= measureLimit) {
			return nil, fmt.Errorf("nomnoml text size %v is outside 0 to %d px", m.size, measureLimit)
		}
		return float64(faces.Face(int(m.weight), m.mono).MeasureText(m.text, float32(m.size)).Width), nil
	})
}

type measureCall struct {
	text         string
	size, weight float64
	mono         bool
}

func parseMeasure(args []any) (measureCall, error) {
	if len(args) != 4 {
		return measureCall{}, fmt.Errorf("%s takes text, size, weight, and mono; it got %d arguments", measureFunction, len(args))
	}
	text, isText := args[0].(string)
	size, isSize := scriptNumber(args[1])
	weight, isWeight := scriptNumber(args[2])
	mono, isMono := args[3].(bool)
	if !isText || !isSize || !isWeight || !isMono {
		return measureCall{}, fmt.Errorf("%s takes a string, two numbers, and a boolean", measureFunction)
	}
	return measureCall{text: text, size: size, weight: weight, mono: mono}, nil
}

func scriptNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func callScript(ctx context.Context, vm *quickjs.VM, function string, args ...any) (any, error) {
	if ctxErr := contextFailure(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	stop := watchInterrupt(ctx, vm)
	defer stop()
	disarm, err := armDeadline(ctx, vm)
	if err != nil {
		return nil, fail(svgrender.FailureEngine, "nomnoml engine deadline failed to arm: %v", err)
	}
	defer disarm()
	out, err := vm.Call(function, args...)
	if err != nil {
		if ctxErr := contextFailure(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, scriptFailure(err)
	}
	if ctxErr := contextFailure(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	return out, nil
}

func scriptFailure(err error) error {
	message := err.Error()
	if jsErr, ok := errors.AsType[*quickjs.Error](err); ok {
		message = jsErr.Error()
	}
	message = firstLine(message)
	switch {
	case strings.Contains(message, "out of memory"), strings.Contains(message, "stack overflow"):
		return fail(svgrender.FailureLimit, "nomnoml engine exceeded its memory or call depth: %s", message)
	case strings.HasPrefix(message, "Error:"), strings.HasPrefix(message, "ParseError"):
		return fail(svgrender.FailureInvalid, "nomnoml rejected the figure: %s", strings.TrimSpace(strings.TrimPrefix(message, "Error:")))
	}
	return fail(svgrender.FailureEngine, "nomnoml engine failed: %s", message)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 512 {
		s = s[:512]
	}
	return s
}

func refuseImports(source string) error {
	for i, line := range strings.Split(source, "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "#import") {
			column := len(line) - len(trimmed) + 1
			span := svgrender.Span{Line: i + 1, Column: column, EndLine: i + 1, EndColumn: column + utf8.RuneCountInString(trimmed)}
			return failAt(svgrender.FailureForbidden, span, "nomnoml imports are refused; paste the imported content into the figure")
		}
	}
	return nil
}

func themedSource(source string, theme Theme) (string, int) {
	prefix, lines := themePrefix(theme)
	if prefix == "" {
		return source, 0
	}
	return prefix + source, lines
}

func themePrefix(theme Theme) (string, int) {
	var b strings.Builder
	lines := 0
	if theme.Stroke != "" {
		fmt.Fprintf(&b, "#stroke: %s\n", theme.Stroke)
		lines++
	}
	if theme.Fill != "" || theme.Tone != "" {
		fmt.Fprintf(&b, "#fill: %s; %s\n", theme.Fill, theme.Tone)
		lines++
	}
	if theme.Stroke != "" || theme.Fill != "" || theme.Tone != "" {
		b.WriteString("#background: transparent\n")
		lines++
	}
	return b.String(), lines
}

func shiftFailure(err error, themeLines int) error {
	failure := svgrender.FailureOf(err)
	if failure.Code != svgrender.FailureInvalid || themeLines == 0 {
		return err
	}
	var line, column int
	if n, _ := fmt.Sscanf(failure.Message, "nomnoml rejected the figure: Parse error at line %d column %d", &line, &column); n != 2 || line <= themeLines {
		return err
	}
	shifted := *failure
	shifted.Span = svgrender.Span{Line: line - themeLines, Column: column, EndLine: line - themeLines, EndColumn: column}
	shifted.Message = strings.Replace(failure.Message, "line "+strconv.Itoa(line), "line "+strconv.Itoa(line-themeLines), 1)
	return &shifted
}

func fail(code svgrender.FailureCode, format string, args ...any) *svgrender.Failure {
	return &svgrender.Failure{Code: code, Message: fmt.Sprintf(format, args...)}
}

func failAt(code svgrender.FailureCode, span svgrender.Span, format string, args ...any) *svgrender.Failure {
	return &svgrender.Failure{Code: code, Message: fmt.Sprintf(format, args...), Span: span}
}

const scriptPrelude = `
globalThis.global = globalThis;
globalThis.console = { log: function () {}, warn: function () {}, error: function () {}, info: function () {}, debug: function () {} };
globalThis.setTimeout = function (fn, delay) {
	if (delay === 0 || delay === undefined) { fn(); return 0; }
	throw new Error("timers are unavailable to figure engines");
};
globalThis.atob = function (input) {
	var alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
	var out = "", bits = 0, count = 0;
	for (var i = 0; i < input.length; i++) {
		var v = alphabet.indexOf(input.charAt(i));
		if (v < 0) { continue; }
		bits = (bits << 6) | v;
		count += 6;
		if (count >= 8) { count -= 8; out += String.fromCharCode((bits >> count) & 255); }
	}
	return out;
};
`

const nomnomlEntry = `
var __nomnoml = module.exports;
globalThis.__graph = function (text) {
	var nodes = 0, edges = 0;
	function walk(part) {
		edges += part.assocs.length;
		for (var i = 0; i < part.nodes.length; i++) {
			nodes++;
			for (var j = 0; j < part.nodes[i].parts.length; j++) { walk(part.nodes[i].parts[j]); }
		}
	}
	walk(__nomnoml.parse(text).root);
	return nodes + " " + edges;
};
globalThis.__render = function (text) {
	var context = {
		font: "",
		measureText: function (s) {
			var size = /([0-9.]+)(pt|px)/.exec(this.font);
			var px = size ? parseFloat(size[1]) * (size[2] === "pt" ? 4 / 3 : 1) : 16;
			var weight = /bold|[6-9]00/.test(this.font) ? 700 : 400;
			var mono = /mono|code|courier|consolas|menlo/i.test(this.font);
			return { width: __measureText(String(s), px, weight, mono) };
		}
	};
	var measuring = { createElement: function () { return { getContext: function () { return context; } }; } };
	return __nomnoml.renderSvg(text, measuring);
};
`
