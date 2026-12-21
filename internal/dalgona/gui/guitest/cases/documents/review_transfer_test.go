//go:build gui

package documents

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

func TestFullTextTransfersAndRecovery(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	full := command(guitest.Field{Name: "aggregatedOutput", Data: output})
	unreadable := missingOutput(full)
	for _, trial := range []cases.Case{
		transferCase("full-text", full, "first record"),
		{Component: 19, Route: "review-output", State: "load-failed", Step: "search-retry", Scene: unreadable, Exercise: func(t *testing.T, r *guitest.Rig) {
			discloseOutput(t, r)
			openFailed(t, r)
			findRecord(t, r, "Find stopped: not_found")
			r.Fixture.Contents[r.Fixture.Turns[0].Items[0].Contents[1].ContentID] = []byte(output)
			require(t, r.Key(key.NameReturn, 0))
			require(t, r.Wait("2 matches in 2 sections of the full text"))
			checkSearch(t, r)
		}},
		{Component: 19, Route: "review-output", State: "load-failed", Step: "changed-revision", Scene: unreadable, Exercise: func(t *testing.T, r *guitest.Rig) {
			discloseOutput(t, r)
			openFailed(t, r)
			findRecord(t, r, "Find stopped: not_found")
			item := r.Fixture.Turns[0].Items[0]
			item.ItemRevision += "-new"
			item.Contents = item.Contents[:1]
			before := thread(t, r).Applied
			require(t, r.Fixture.Notify("item/completed", map[string]any{"turnId": "turn-1", "item": item}))
			require(t, r.Until("replacement item", func() bool { return thread(t, r).Applied > before }))
			require(t, r.Key(key.NameReturn, 0))
			require(t, r.Wait("Find stopped: the recorded source changed before it could be read"))
			checkSearch(t, r)
		}},
		transferCase("spilled-output", guitest.Scene{Setup: spill}, strings.TrimSuffix(spillLine, "\n")),
	} {
		t.Run(trial.Name(), func(t *testing.T) {
			for _, size := range []image.Point{image.Pt(320, 320), image.Pt(900, 600)} {
				t.Run(size.String(), func(t *testing.T) {
					spec := trial.Scene
					spec.Size = size
					spec.TextScale = 1
					if size.X == 320 {
						spec.TextScale = 2
					}
					rig, err := guitest.New(t, assets, spec)
					require(t, err)
					trial.Exercise(t, rig)
				})
			}
		})
	}
}

func transferCase(state string, scene guitest.Scene, marker string) cases.Case {
	var path string
	scene.ConfigureTranscript = func(t testing.TB, d *transcript.Deps) {
		path = filepath.Join(t.TempDir(), "full-text.txt")
		d.Save = func(_ context.Context, req platform.DialogRequest) (platform.DialogResult, error) {
			if req.Kind != platform.DialogSaveFile || req.SuggestedName != "full-text.txt" {
				return platform.DialogResult{}, fmt.Errorf("unexpected export request: %+v", req)
			}
			return platform.DialogResult{Files: []string{path}}, nil
		}
	}
	return cases.Case{Component: 19, Route: "review-output", State: state, Step: "copy-export", Scene: scene, Exercise: func(t *testing.T, r *guitest.Rig) {
		discloseOutput(t, r)
		require(t, r.Click("Open full text"))
		waitReview(t, r, marker)
		refs := r.Fixture.Turns[0].Items[0].Contents
		want := "cat results.txt\n\n" + string(r.Fixture.Contents[refs[len(refs)-1].ContentID])
		require(t, r.Click("Copy all"))
		require(t, r.Wait("Copied the full text:"))
		mime, data, ok := r.Router.WriteClipboard()
		if !ok || mime != "application/text" || string(data) != want {
			t.Fatalf("clipboard %q: got %d bytes, want %d", mime, len(data), len(want))
		}
		checkReview(t, r)
		require(t, r.Click("Export"))
		require(t, r.Wait("Exported the full text to "+path))
		saved, err := os.ReadFile(path)
		require(t, err)
		if string(saved) != want {
			t.Fatalf("export: got %d bytes, want %d", len(saved), len(want))
		}
		checkReview(t, r)
	}}
}
