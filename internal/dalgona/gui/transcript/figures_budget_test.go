//go:build gui

package transcript

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

func tiledState(pixels int, seen uint64) *figureState {
	return &figureState{seen: seen, png: image.NewRGBA(image.Rect(0, 0, pixels, 1))}
}

func TestWindowTextureBudgetDropsTheLeastRecentlySeenTiledCanvases(t *testing.T) {
	oldest, older, newest, plain := tiledState(10, 1), tiledState(10, 2), tiledState(10, 3), tiledState(0, 0)
	tr := &Transcript{figures: map[document.Key]*figureState{{Hash: 1}: oldest, {Hash: 2}: newest, {Hash: 3}: older, {Hash: 4}: plain}}
	tr.trimTextures(100)
	if oldest.png != nil {
		t.Fatal("120 texture bytes in a 100-byte window kept the least recently seen image")
	}
	if older.png == nil || newest.png == nil || plain.png == nil {
		t.Fatalf("the budget dropped more than it needed: older=%v newest=%v plain=%v", older.png != nil, newest.png != nil, plain.png != nil)
	}
}

func budgetPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	const spareCapacity = 13
	data := make([]byte, buf.Len(), buf.Len()+spareCapacity)
	copy(data, buf.Bytes())
	return data
}

func deliverFigure(t *testing.T, tr *Transcript, key string, pngData []byte) {
	t.Helper()
	_, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	fetch := &figureFetch{cancel: cancel, seen: tr.figureClock}
	if tr.figureFetches == nil {
		tr.figureFetches = make(map[string]*figureFetch)
	}
	tr.figureFetches[key] = fetch
	fetch.publish(tr.figureLedger(), figureReadResult{PNG: pngData}, nil)
	tr.pollFigures()
}

func TestFigureLedgerChargesOnlyLiveRasterAndPNGStorage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		img   image.Image
		bytes int
	}{
		{"gray", image.NewGray(image.Rect(0, 0, 7, 3)), 21},
		{"rgba", image.NewNRGBA(image.Rect(0, 0, 7, 3)), 84},
		{"rgba64", image.NewNRGBA64(image.Rect(0, 0, 7, 3)), 168},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkSharedFigureCharge(t, tc.img, tc.bytes)
		})
	}
}

func checkSharedFigureCharge(t *testing.T, img image.Image, decoded int) {
	t.Helper()
	data := budgetPNG(t, img)
	want := decoded + cap(data)
	ledger := figure.NewPixelLedger(want)
	tr := &Transcript{figurePixels: ledger}
	defer tr.Close()
	deliverFigure(t, tr, "a", data)
	a, b := tr.figureState(document.Block{Key: document.Key{Hash: 1}}), tr.figureState(document.Block{Key: document.Key{Hash: 2}})
	a.key, b.key = "a", "a"
	applySettledFigureReply(a, tr.figureResults["a"])
	applySettledFigureReply(b, tr.figureResults["a"])
	tr.sweepFigures()
	if got := ledger.Used(); got != want || a.png == nil || b.png == nil {
		t.Fatalf("two views of one cached figure use %d bytes, want %d with both views live", got, want)
	}
	checkExternalFigureEviction(t, tr, a, b)
}

func checkExternalFigureEviction(t *testing.T, tr *Transcript, a, b *figureState) {
	t.Helper()
	ledger := tr.figureLedger()
	if err := ledger.Charge("other window", 1, func() {}); err != nil {
		t.Fatal(err)
	}
	if got := ledger.Used(); got != 1 || rasterOf(a.png).img != nil || rasterOf(b.png).data != nil {
		t.Fatalf("external eviction left figure storage reachable; ledger = %d, want only the other window's byte", got)
	}
	tr.sweepFigures()
	if _, ok := tr.figureResults["a"]; ok || a.png != nil || b.png != nil {
		t.Fatal("evicted figure was still available after frame cleanup")
	}
	ledger.Discharge("other window")
}

func TestFigureLedgerRejectsOversizeAndReleasesReplacedReplies(t *testing.T) {
	data := budgetPNG(t, image.NewGray(image.Rect(0, 0, 5, 3)))
	want := 15 + cap(data)
	ledger := figure.NewPixelLedger(2 * want)
	tr := &Transcript{figurePixels: ledger}
	defer tr.Close()
	deliverFigure(t, tr, "a", data)
	s := tr.figureState(document.Block{})
	s.key = "a"
	applySettledFigureReply(s, tr.figureResults["a"])
	for _, bad := range [][]byte{[]byte("not a PNG"), budgetPNG(t, image.NewGray(image.Rect(0, 0, 32, 32)))} {
		deliverFigure(t, tr, "a", bad)
		reply := tr.figureResults["a"]
		requireFailedReplacement(t, reply, s, ledger)
		deliverFigure(t, tr, "a", data)
		applySettledFigureReply(s, tr.figureResults["a"])
		if ledger.Used() != want || s.png == nil {
			t.Fatalf("retry did not recover the original %d-byte figure", want)
		}
	}
	tr.retryFigure("a")
	if ledger.Used() != 0 || s.png != nil {
		t.Fatal("retry left the old figure reachable")
	}
}

func requireFailedReplacement(t *testing.T, reply figureReply, s *figureState, ledger *figure.PixelLedger) {
	t.Helper()
	if reply.err == nil || reply.img != nil || s.png != nil || ledger.Used() != 0 {
		t.Fatalf("failed replacement retained storage: err=%v, bytes=%d", reply.err, ledger.Used())
	}
}

func TestFigureLedgerRejectsOutOfRangeWidthEvenWithRoom(t *testing.T) {
	data := budgetPNG(t, image.NewGray(image.Rect(0, 0, 16385, 1)))
	ledger := figure.NewPixelLedger(cap(data) + 16385)
	tr := &Transcript{figurePixels: ledger}
	defer tr.Close()
	deliverFigure(t, tr, "wide", data)
	if reply := tr.figureResults["wide"]; reply.err == nil || reply.img != nil || ledger.Used() != 0 {
		t.Fatalf("out-of-range PNG retained a raster or lost its error: %v, bytes=%d", reply.err, ledger.Used())
	}
}

func TestStaleFigureFetchCannotDisplaceCurrentViewOnPoll(t *testing.T) {
	data := budgetPNG(t, image.NewGray(image.Rect(0, 0, 2, 3)))
	want := cap(data) + 6
	ledger := figure.NewPixelLedger(2 * want)
	tr := &Transcript{figurePixels: ledger}
	defer tr.Close()
	deliverFigure(t, tr, "current", data)
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	stale := &figureFetch{cancel: cancel, seen: tr.figureClock}
	tr.figureFetches["stale"] = stale
	stale.publish(ledger, figureReadResult{PNG: budgetPNG(t, image.NewGray(image.Rect(0, 0, 2, 3)))}, nil)
	if ledger.Used() != 2*want {
		t.Fatal("the queued reply was not charged alongside the displayed figure")
	}
	tr.figureClock++
	tr.sweepFigures()
	if _, ok := tr.figureResults["stale"]; ok || ledger.Used() != want || rasterOf(tr.figureResults["current"].img).img == nil {
		t.Fatalf("stale completion changed the retained view: got %d bytes, want %d", ledger.Used(), want)
	}
}

func TestFigureEntryEvictionAndCloseDischargeOnlyOwnedBytes(t *testing.T) {
	data := budgetPNG(t, image.NewGray(image.Rect(0, 0, 2, 2)))
	want := cap(data) + 4
	ledger := figure.NewPixelLedger(130 * want)
	if err := ledger.Charge("other view", 1, func() {}); err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{figurePixels: ledger}
	defer tr.Close()
	for i := range 129 {
		owned := make([]byte, len(data), cap(data))
		copy(owned, data)
		deliverFigure(t, tr, fmt.Sprint(i), owned)
	}
	if got := ledger.Used(); got != 128*want+1 || len(tr.figureResults) != 128 {
		t.Fatalf("entry eviction retained %d bytes, want %d including the other view", got, 128*want+1)
	}
	tr.Close()
	if got := ledger.Used(); got != 1 {
		t.Fatalf("close left %d bytes, want only the other view's byte", got)
	}
}

func TestFigureCancellationReleasesQueuedAndLateReplies(t *testing.T) {
	withTranscript(t, assistantTurn("Before."), func(t *testing.T, h *harness) {
		r := figureReplicaRow(t)
		r.entry.Thread = h.key
		data := budgetPNG(t, image.NewGray(image.Rect(0, 0, 4, 4)))
		ledger := figure.NewPixelLedger(cap(data) + 16)
		tr := &Transcript{env: h.tr.env, figurePixels: ledger}
		defer tr.Close()
		tr.env.View = h.d.owner.View()
		f := &frame{row: r}
		b := r.doc.Block(0)
		s := tr.figureState(b)
		release := make(chan struct{})
		tr.deps.Call = func(_ context.Context, _ client.Link, _ string, _, out any) error {
			<-release
			out.(*figureReadResult).PNG = data
			return nil
		}
		if _, ready := tr.figureAsset(f, b, s, "svg"); ready {
			t.Fatal("a new RPC settled on the frame path")
		}
		h.wait()
		tr.retryFigure(s.key)
		close(release)
		h.wait()
		tr.pollFigures()
		if ledger.Used() != 0 || len(tr.figureResults) != 0 {
			t.Fatal("a canceled fetch republished its late result")
		}
		if _, ready := tr.figureAsset(f, b, s, "svg"); ready {
			t.Fatal("retry reused a canceled response")
		}
		h.wait()
		if ledger.Used() != cap(data)+16 {
			t.Fatal("the completed but unpolled reply bypassed the byte budget")
		}
		tr.retryFigure(s.key)
		tr.pollFigures()
		if ledger.Used() != 0 || len(tr.figureResults) != 0 {
			t.Fatal("canceling a completed fetch retained its queued result")
		}
	})
}
