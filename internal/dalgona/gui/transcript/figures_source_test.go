//go:build gui

package transcript

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/marksani"
)

const zoomFigureTurn = "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"400\" height=\"40\"><rect width=\"400\" height=\"40\" fill=\"#204060\"/></svg>\n```"

func figureReplicaRow(t *testing.T) *row {
	t.Helper()
	r := testFigureRow(t)
	diagram := func(start int) marksani.Block {
		return marksani.Block{
			Kind: marksani.Diagram, Language: "svg", Span: marksani.Span{Start: start, End: start + 20},
			Runs: []marksani.Run{{Kind: marksani.Text, Span: marksani.Span{Start: start + 7, End: start + 13}, Text: "<svg/>"}},
		}
	}
	formula := func(start int) marksani.Block {
		return marksani.Block{
			Kind: marksani.Formula, Span: marksani.Span{Start: start, End: start + 8},
			Runs: []marksani.Run{{Kind: marksani.Text, Span: marksani.Span{Start: start + 2, End: start + 5}, Text: "x+1"}},
		}
	}
	topDiagram, topFormula := diagram(70), formula(92)
	topDiagram.ID, topFormula.ID = "plain", "display"
	item := marksani.Block{Kind: marksani.ListItem, Span: marksani.Span{Start: 50, End: 68}, Children: []marksani.Block{formula(54)}}
	rep := document.Replica{
		Generation: r.id.Item, DialectRevision: marksani.DialectRevision, Revision: 1, Through: 140,
		Sealed: []marksani.Block{
			{ID: "quoted", Kind: marksani.Quote, Span: marksani.Span{End: 48}, Children: []marksani.Block{diagram(0), diagram(24)}},
			{ID: "list", Kind: marksani.UnorderedList, Span: item.Span, Children: []marksani.Block{item}},
			topDiagram, topFormula,
		},
		Tail: []marksani.Block{
			{ID: "pending", Kind: marksani.Quote, Span: marksani.Span{Start: 102, End: 140}, Children: []marksani.Block{diagram(104), formula(128)}},
		},
	}
	doc, _, err := document.NewReplica(document.Header{Identity: r.id, Format: document.FormatReplica, Open: true}, nil, rep)
	if err != nil {
		t.Fatal(err)
	}
	r.doc = doc
	return r
}

type figureTarget struct {
	block, kind, start string
}

func checkFigureTarget(t *testing.T, request any, want figureTarget) {
	t.Helper()
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["block"]) != strconv.Quote(want.block) || string(fields["kind"]) != strconv.Quote(want.kind) || string(fields["runStart"]) != want.start {
		t.Fatalf("figure request %s, want owner %q, kind %q, runStart %q (empty means absent)", data, want.block, want.kind, want.start)
	}
}

func TestNativeFigureSelectorsSurviveRetryAndExport(t *testing.T) {
	withTranscript(t, assistantTurn("Before."), func(t *testing.T, h *harness) {
		r := figureReplicaRow(t)
		r.entry.Thread = h.key
		tr := &Transcript{env: h.tr.env, palette: h.tr.palette}
		tr.env.View = h.d.owner.View()
		f := &frame{gtx: layout.Context{Ops: new(op.Ops), Metric: h.metric}, env: tr.env, row: r, column: 600}
		var request any
		tr.deps.Call = func(_ context.Context, _ client.Link, method string, params, _ any) error {
			if method != rpc.MethodFigureRead {
				t.Errorf("unexpected method %q", method)
			}
			request = params
			return errNoDocumentRPC
		}
		render := func(b document.Block) any {
			request = nil
			tr.special(f, b)
			h.wait()
			tr.pollFigures()
			return request
		}
		for i, want := range []figureTarget{
			{"quoted", "svg", "0"},
			{"quoted", "svg", "24"},
			{"list", "math", "54"},
			{"plain", "svg", ""},
			{"display", "math", ""},
		} {
			b := r.doc.Block(i)
			checkFigureTarget(t, render(b), want)
			s := tr.figures[b.Key]
			tr.retryFigure(s.key)
			checkFigureTarget(t, render(b), want)
			request = nil
			export := figureRasterAt(tr.deps.Call, client.Link{}, s.params)
			if err := export(io.Discard, 2); !errors.Is(err, errNoDocumentRPC) {
				t.Fatalf("export error = %v", err)
			}
			checkFigureTarget(t, request, want)
		}
		for _, i := range []int{5, 6} {
			if got := render(r.doc.Block(i)); got != nil {
				t.Fatalf("unsealed leaf %d sent a figure request: %+v", i, got)
			}
		}
	})
}

func blockFigureSource(t *testing.T, h *harness, button string) (context.Context, func()) {
	t.Helper()
	gate := make(chan struct{})
	entered := make(chan context.Context, 1)
	call := h.tr.deps.Call
	h.tr.deps.Call = func(ctx context.Context, link client.Link, method string, params, result any) error {
		if method == rpc.MethodDocumentSource {
			select {
			case entered <- ctx:
			default:
			}
			guard, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			if err := awaitTranscriptGate(guard, gate); err != nil {
				return err
			}
		}
		return call(ctx, link, method, params, result)
	}
	h.click(button)
	h.wait()
	select {
	case ctx := <-entered:
		if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
			t.Fatalf("%s did not return with a live, deadline-bound source request: %v", button, ctx.Err())
		}
		return ctx, func() { close(gate) }
	default:
		t.Fatalf("%s did not start source paging", button)
		return nil, nil
	}
}

func expectNoFigureSource(t *testing.T, h *harness) {
	t.Helper()
	if mime, data, ok := h.router.WriteClipboard(); ok {
		t.Fatalf("unexpected clipboard write of %q as %q", data, mime)
	}
}

func TestFigureSourceCopyReturnsBeforePagingAndWritesOnceOnNextFrame(t *testing.T) {
	for _, tc := range []struct {
		button, turn, want, what string
	}{
		{"Copy source", zoomFigureTurn, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"400\" height=\"40\"><rect width=\"400\" height=\"40\" fill=\"#204060\"/></svg>\n", messages.ReaderFigureSource("svg")},
		{"Copy TeX", "$$\\frac{x}{2}  $$\n", "\\frac{x}{2}  ", "TeX source"},
	} {
		t.Run(tc.button, func(t *testing.T) {
			withTranscriptDeps(t, "", mathDeps(t), assistantTurn(tc.turn), func(t *testing.T, h *harness) {
				defer h.tr.Close()
				woke := make(chan struct{}, 1)
				h.tr.deps.Wake = func() {
					select {
					case woke <- struct{}{}:
					default:
					}
				}
				_, release := blockFigureSource(t, h, tc.button)
				h.frame()
				expectNoFigureSource(t, h)
				release()
				h.wait()
				select {
				case <-woke:
				default:
					t.Fatal("the completed source did not request a frame")
				}
				expectNoFigureSource(t, h)
				h.frame()
				assertActionClipboard(t, h, tc.want)
				if h.tr.notice != messages.ReaderCopiedSource(tc.what) {
					t.Fatalf("copy notice = %q", h.tr.notice)
				}
				h.frame()
				expectNoFigureSource(t, h)
			})
		})
	}
}

func TestFigureSourceCopyCancelsOnRevisionChangeOrClose(t *testing.T) {
	for _, action := range []string{"revision", "close"} {
		t.Run(action, func(t *testing.T) {
			withTranscript(t, assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
				defer h.tr.Close()
				ctx, release := blockFigureSource(t, h, "Copy source")
				if action == "close" {
					h.tr.Close()
				} else {
					turn := h.d.turns[0]
					item := turn.Items[0]
					item.ItemRevision += "-updated"
					h.d.event(h.key.Thread, "item/completed", map[string]any{"turnId": turn.TurnID, "item": item})
					h.frame()
				}
				if !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatalf("%s left source paging active: %v", action, ctx.Err())
				}
				release()
				h.wait()
				if action != "close" {
					h.frame()
				}
				expectNoFigureSource(t, h)
			})
		})
	}
}

func TestFigureSourceCopyDiscardsCompletedSourceAfterThreadSwitch(t *testing.T) {
	withTranscript(t, assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		defer h.tr.Close()
		_, release := blockFigureSource(t, h, "Copy source")
		release()
		h.wait()
		original := h.key
		h.key.Thread = "closed-thread"
		h.frame()
		h.key = original
		h.frame()
		expectNoFigureSource(t, h)
	})
}

func TestFailedFigureSourceCopyReportsErrorWithoutWriting(t *testing.T) {
	withTranscript(t, assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		defer h.tr.Close()
		call := h.tr.deps.Call
		h.tr.deps.Call = func(ctx context.Context, link client.Link, method string, params, result any) error {
			if method == rpc.MethodDocumentSource {
				return errNoDocumentRPC
			}
			return call(ctx, link, method, params, result)
		}
		_, release := blockFigureSource(t, h, "Copy source")
		release()
		h.frame()
		if h.tr.notice != messages.ReaderCopyFailed(errNoDocumentRPC.Error()) {
			t.Fatalf("source read failure reported %q", h.tr.notice)
		}
		expectNoFigureSource(t, h)
	})
}

func figureDeps(t *testing.T, write func([]byte) error) Deps {
	t.Helper()
	deps, _ := imageClipboardDeps(t, write)
	faces := mathDeps(t)
	deps.Math, deps.MathText, deps.FigureText = faces.Math, faces.MathText, faces.FigureText
	return deps
}

func awaitFigure(t *testing.T, h *harness) {
	t.Helper()
	h.size = image.Pt(800, 900)
	waitFor(t, "the rendered svg figure", func() bool {
		h.frame()
		return h.has("svg figure")
	})
}

func formulaBounds(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	h.frame()
	for _, n := range h.nodes {
		if strings.HasPrefix(n.Desc.Label, "formula: ") {
			return n.Desc.Bounds
		}
	}
	t.Fatalf("no display formula among %q", h.labels())
	return image.Rectangle{}
}

func TestWideDisplayFormulaScrollsInsideItsColumn(t *testing.T) {
	terms := make([]string, 60)
	for i := range terms {
		terms[i] = "x_{" + strconv.Itoa(i+1) + "}"
	}
	turn := assistantTurn("Before.\n\n$$" + strings.Join(terms, "+") + "$$\n")
	withTranscriptDeps(t, "", mathDeps(t), turn, func(t *testing.T, h *harness) {
		h.size = image.Pt(400, 900)
		if got := formulaBounds(t, h); got.Dx() >= 400 || got.Dx() <= 0 {
			t.Fatalf("formula bounds = %v, want a width inside the 400 pixel window", got)
		}
		h.click("Pan right formula")
		s := formulaState(h)
		if s == nil || s.zoom.pan <= 0 || s.zoom.over <= 0 {
			t.Fatalf("Pan right left the formula state %+v", s)
		}
		if got := formulaBounds(t, h); got.Dx() >= 400 {
			t.Fatalf("panned formula bounds = %v, want them inside the window", got)
		}
		h.click("Pan left formula")
		if s.zoom.pan != 0 {
			t.Fatalf("pan after Pan left = %d, want 0", s.zoom.pan)
		}
	})
}

func formulaState(h *harness) *figureState {
	var s *figureState
	for _, st := range h.tr.figures {
		if st.formula != nil {
			s = st
		}
	}
	return s
}

func savingDeps(deps Deps, dest string) Deps {
	deps.Save = func(context.Context, platform.DialogRequest) (platform.DialogResult, error) {
		return platform.DialogResult{Files: []string{dest}}, nil
	}
	return deps
}

func TestSaveSourceStartsPagingOnlyAfterDestination(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "figure.svg")
	var href *harness
	baseline := make(chan int, 1)
	saveSawSource := make(chan bool, 1)
	deps := figureDeps(t, nil)
	deps.Save = func(context.Context, platform.DialogRequest) (platform.DialogResult, error) {
		saveSawSource <- len(href.d.readsOf("a1.text")) > <-baseline
		return platform.DialogResult{Files: []string{dest}}, nil
	}
	withTranscriptLive(t, deps, assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		href = h
		awaitFigure(t, h)
		baseline <- len(h.d.readsOf("a1.text"))
		h.click("Save source")
		select {
		case saw := <-saveSawSource:
			if saw {
				t.Fatal("figure source paging finished before destination selection")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the export worker did not request a destination")
		}
		h.settleUntil("Saved the svg source to " + dest)
		if len(h.d.readsOf("a1.text")) == 0 {
			t.Fatal("the export completed without paging figure source")
		}
	})
}

func TestSaveSourceWritesTheExactFigureAndFormulaSource(t *testing.T) {
	dir := t.TempDir()
	figureDest, formulaDest := filepath.Join(dir, "figure.svg"), filepath.Join(dir, "formula.tex")
	withTranscriptLive(t, savingDeps(figureDeps(t, nil), figureDest), assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		h.click("Save source")
		h.settleUntil("Saved the svg source to " + figureDest)
	})
	got, err := os.ReadFile(figureDest)
	if want := "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"400\" height=\"40\"><rect width=\"400\" height=\"40\" fill=\"#204060\"/></svg>\n"; err != nil || string(got) != want {
		t.Fatalf("saved figure source %q, err %v; want the fence body %q", got, err, want)
	}
	withTranscriptDeps(t, "", savingDeps(mathDeps(t), formulaDest), assistantTurn("$$\\frac{x}{2}  $$\n"), func(t *testing.T, h *harness) {
		h.click("Save source")
		h.settleUntil("Saved the TeX source to " + formulaDest)
	})
	got, err = os.ReadFile(formulaDest)
	if want := "\\frac{x}{2}  "; err != nil || string(got) != want {
		t.Fatalf("saved formula source %q, err %v; want %q", got, err, want)
	}
}
