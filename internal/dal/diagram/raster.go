package diagram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/d2lang/d2/d2renderers/d2fonts"
	"github.com/d2lang/d2/d2renderers/d2svg"
	"github.com/d2lang/d2/d2target"
	"github.com/d2lang/d2/d2themes/d2themescatalog"
	mermaid "github.com/zkrebbekx/go-mermaid"

	"github.com/gosuda/dalgona/internal/dal/diagramtheme"
	"github.com/gosuda/dalgona/internal/dal/svgrender"
)

const (
	cellLogicalWidth  = 10.0
	cellLogicalHeight = 20.0
	cellPixelWidth    = 20.0
	cellPixelHeight   = 40.0
	maxRasterSide     = 3200.0
	minRasterScale    = 0.25
	maxRasterScale    = 2.0
	d2XHeight         = 0.486
)

func resolveDesignPalette(req Request) (string, diagramtheme.Palette) {
	return diagramtheme.Resolve(req.Palette, req.Dark)
}

var bundledFaces = sync.OnceValues(loadBundledFaces)

func loadBundledFaces() (*svgrender.TextFaces, error) {
	sans, err := lookupD2Family(d2fonts.SourceSansPro)
	if err != nil {
		return nil, err
	}
	mono, err := lookupD2Family(d2fonts.SourceCodePro)
	if err != nil {
		return nil, err
	}
	return svgrender.NewTextFaces(svgrender.Fonts{Sans: sans, Mono: mono})
}

func lookupD2Family(family d2fonts.FontFamily) (map[int][]byte, error) {
	styles := []struct {
		weight int
		style  d2fonts.FontStyle
	}{
		{400, d2fonts.FONT_STYLE_REGULAR},
		{600, d2fonts.FONT_STYLE_SEMIBOLD},
		{700, d2fonts.FONT_STYLE_BOLD},
	}
	out := make(map[int][]byte, len(styles))
	for _, s := range styles {
		data, ok := d2fonts.LookupFace(family.Font(0, s.style))
		if !ok || len(data) == 0 {
			return nil, fmt.Errorf("missing bundled d2 font %s/%s", family, s.style)
		}
		out[s.weight] = data
	}
	return out, nil
}

func renderDiagramSVG(ctx context.Context, req Request, compiled *d2target.Diagram) ([]byte, svgrender.Profile, error) {
	paletteName, palette := resolveDesignPalette(req)
	switch req.Kind {
	case KindMermaid:
		svg, err := mermaid.Render(req.Source, mermaid.WithCustomTheme(paletteName, mermaidPalette(palette)), mermaid.WithPadding(16))
		return svg, svgrender.ProfileMermaid, err
	case KindD2:
		if compiled == nil {
			var err error
			if compiled, err = compileD2(ctx, req.Source); err != nil {
				return nil, 0, err
			}
		}
		svg, err := renderD2SVG(compiled, palette)
		return svg, svgrender.ProfileD2, err
	case KindSVG:
		return []byte(req.Source), svgrender.ProfileSVG, nil
	}
	return nil, 0, ErrUnsupported
}

func mermaidPalette(p diagramtheme.Palette) mermaid.Palette {
	return mermaid.Palette{
		Background: p.Canvas,
		NodeFill:   p.Surface,
		NodeStroke: p.Strong,
		Text:       p.Text,
		Edge:       p.AccentText,
	}
}

func renderD2SVG(compiled *d2target.Diagram, p diagramtheme.Palette) ([]byte, error) {
	pad := int64(16)
	themeID := d2themescatalog.NeutralDefault.ID
	if p.Dark {
		themeID = d2themescatalog.DarkFlagshipTerrastruct.ID
	}
	omit := true
	return d2svg.Render(compiled, &d2svg.RenderOpts{
		Pad:            &pad,
		ThemeID:        &themeID,
		ThemeOverrides: d2ThemeOverrides(p),
		NoXMLTag:       &omit,
		OmitVersion:    &omit,
	})
}

func d2ThemeOverrides(p diagramtheme.Palette) *d2target.ThemeOverrides {
	return &d2target.ThemeOverrides{
		N1:  &p.Text,
		N2:  &p.Dim,
		N3:  &p.Faint,
		N4:  &p.Strong,
		N5:  &p.Line,
		N6:  &p.Surface,
		N7:  &p.Canvas,
		B1:  &p.Strong,
		B2:  &p.AccentText,
		B3:  &p.Line,
		B4:  &p.Tone,
		B5:  &p.Surface,
		B6:  &p.Surface,
		AA2: &p.AccentText,
		AA4: &p.Tone,
		AA5: &p.Surface,
		AB4: &p.Tone,
		AB5: &p.Surface,
	}
}

type rasterized struct {
	png  []byte
	cols int
	rows int
}

func rasterizeSVG(svg []byte, profile svgrender.Profile, maxCols, maxRows int) (rasterized, error) {
	faces, err := bundledFaces()
	if err != nil {
		return rasterized{}, err
	}
	list, err := svgrender.DecodeSVG(svg, svgrender.DecodeOptions{
		Profile: profile,
		Scale:   1,
		XHeight: d2XHeight,
	})
	if err != nil {
		return rasterized{}, err
	}
	if list.Width <= 0 || list.Height <= 0 {
		return rasterized{}, errors.New("diagram has empty bounds")
	}
	cols, rows, scale := fitImageGrid(float64(list.Width), float64(list.Height), maxCols, maxRows)
	var buf bytes.Buffer
	if err := svgrender.WritePNG(&buf, list, faces, scale); err != nil {
		return rasterized{}, err
	}
	return rasterized{png: buf.Bytes(), cols: cols, rows: rows}, nil
}

func fitImageGrid(w, h float64, maxCols, maxRows int) (int, int, float32) {
	maxRows = min(max(maxRows, 1), maxKittyRows)
	maxCols = max(maxCols, 1)
	natCols := math.Ceil(w / cellLogicalWidth)
	natRows := math.Ceil(h / cellLogicalHeight)
	ratio := math.Min(1, math.Min(float64(maxCols)/natCols, float64(maxRows)/natRows))
	cols := clampInt(int(math.Round(natCols*ratio)), 1, maxCols)
	rows := clampInt(int(math.Round(natRows*ratio)), 1, maxRows)
	pxScale := math.Min((float64(cols)*cellPixelWidth)/w, (float64(rows)*cellPixelHeight)/h)
	pxScale = math.Min(pxScale, math.Min(maxRasterSide/w, maxRasterSide/h))
	pxScale = math.Max(minRasterScale, math.Min(maxRasterScale, pxScale))
	return cols, rows, float32(pxScale)
}

func clampInt(v, lo, hi int) int {
	return min(max(v, lo), hi)
}
