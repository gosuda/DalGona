//go:build gui

package platform

import (
	"fmt"
	"sync"

	giofont "gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/fontfaces"
)

const (
	TitleFace giofont.Typeface = `"Bricolage Grotesque", Pretendard`
	ProseFace giofont.Typeface = `"Hanken Grotesk", Pretendard`
	CodeFace  giofont.Typeface = `monospace, "Source Code Pro", Pretendard`
	IconFace  giofont.Typeface = `"Symbols Nerd Font Mono"`

	FigureCodeFace giofont.Typeface = `"Source Code Pro", Pretendard`
)

type bundledFace struct {
	family giofont.Typeface
	weight theme.Weight
	style  giofont.Style
	data   []byte
}

var fontCatalog = [...]bundledFace{
	{"Bricolage Grotesque", theme.WeightTitle, giofont.Regular, face("BricolageGrotesque-600.ttf")},
	{"Bricolage Grotesque", theme.WeightControl, giofont.Regular, face("BricolageGrotesque-650.ttf")},
	{"Bricolage Grotesque", theme.WeightStrong, giofont.Regular, face("BricolageGrotesque-700.ttf")},
	{"Hanken Grotesk", theme.WeightText, giofont.Regular, face("HankenGrotesk-400.ttf")},
	{"Hanken Grotesk", theme.WeightTitle, giofont.Regular, face("HankenGrotesk-600.ttf")},
	{"Hanken Grotesk", theme.WeightStrong, giofont.Regular, face("HankenGrotesk-700.ttf")},
	{"Hanken Grotesk", theme.WeightTitle, giofont.Italic, face("HankenGrotesk-Italic-600.ttf")},
	{"Hanken Grotesk", theme.WeightStrong, giofont.Italic, face("HankenGrotesk-Italic-700.ttf")},
	{"Pretendard", theme.WeightText, giofont.Regular, face("Pretendard-400.otf")},
	{"Pretendard", theme.WeightTitle, giofont.Regular, face("Pretendard-600.otf")},
	{"Pretendard", theme.WeightStrong, giofont.Regular, face("Pretendard-700.otf")},
	{"Source Code Pro", theme.WeightText, giofont.Regular, face("SourceCodePro-400.ttf")},
	{"Source Code Pro", theme.WeightStrong, giofont.Regular, face("SourceCodePro-700.ttf")},
	{"Symbols Nerd Font Mono", theme.WeightText, giofont.Regular, face("SymbolsNerdSubset.ttf")},
}

func face(name string) []byte {
	data, err := fontfaces.Face(name)
	if err != nil {
		panic(err)
	}
	return data
}

var FontCollection = sync.OnceValues(parseFontCatalog)

func parseFontCatalog() ([]giofont.FontFace, error) {
	faces := make([]giofont.FontFace, 0, len(fontCatalog))
	for _, bundled := range fontCatalog {
		face, err := opentype.Parse(bundled.data)
		if err != nil {
			return nil, fmt.Errorf("parse bundled font %s %d %s: %w", bundled.family, bundled.weight, bundled.style, err)
		}
		faces = append(faces, giofont.FontFace{
			Font: giofont.Font{Typeface: bundled.family, Weight: FontWeight(bundled.weight), Style: bundled.style},
			Face: face,
		})
	}
	return faces, nil
}

func FigureFaces() (sans, mono, hangul map[int][]byte) {
	return familyFaces("Hanken Grotesk"), familyFaces("Source Code Pro"), familyFaces("Pretendard")
}

func familyFaces(family giofont.Typeface) map[int][]byte {
	faces := map[int][]byte{}
	for _, bundled := range fontCatalog {
		if bundled.family == family && bundled.style == giofont.Regular {
			faces[int(bundled.weight)] = bundled.data
		}
	}
	return faces
}

func FontWeight(w theme.Weight) giofont.Weight {
	return giofont.Weight(w - theme.WeightText)
}

func NewShaper() (*text.Shaper, error) {
	faces, err := FontCollection()
	if err != nil {
		return nil, err
	}
	return text.NewShaper(text.WithCollection(faces)), nil
}
