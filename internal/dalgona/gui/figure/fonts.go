package figure

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
	figmath "github.com/gosuda/marksani/math"
)

type Fonts struct {
	Math   []byte
	Sans   map[int][]byte
	Mono   map[int][]byte
	Hangul map[int][]byte
}

const regularWeight = 400

func NewTextFaces(f Fonts) (*TextFaces, error) {
	if len(f.Sans) == 0 || len(f.Hangul) == 0 {
		return nil, fmt.Errorf("the figure renderer received no prose or Hangul faces; start it with the bundled fonts")
	}
	if len(f.Mono) == 0 {
		return nil, fmt.Errorf("the figure renderer received no code or Hangul faces; start it with the bundled fonts")
	}
	return svgrender.NewTextFaces(svgrender.Fonts{Sans: f.Sans, Mono: f.Mono, Hangul: f.Hangul})
}

type faceSource func() (*TextFaces, error)

type formulaFaces struct {
	font *figmath.Font
	text figmath.TextFace
}

type formulaSource func() (formulaFaces, error)

func (f Fonts) sources() (faceSource, formulaSource) {
	faces := faceSource(sync.OnceValues(func() (*TextFaces, error) { return NewTextFaces(f) }))
	formulas := sync.OnceValues(func() (formulaFaces, error) {
		if len(f.Math) == 0 {
			return formulaFaces{}, errors.New("the figure renderer received no math font; start it with the bundled fonts")
		}
		text, err := faces()
		if err != nil {
			return formulaFaces{}, err
		}
		font, err := figmath.ParseFont(f.Math)
		if err != nil {
			return formulaFaces{}, err
		}
		return formulaFaces{font: font, text: mathTextFace{inner: text.Face(regularWeight, false)}}, nil
	})
	return faces, formulas
}

func (f Fonts) manifest() string {
	h := sha256.New()
	writeFace(h, 0, f.Math)
	for _, family := range [...]map[int][]byte{f.Sans, f.Mono, f.Hangul} {
		h.Write(binary.LittleEndian.AppendUint64(nil, uint64(len(family))))
		for _, weight := range slices.Sorted(maps.Keys(family)) {
			writeFace(h, weight, family[weight])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeFace(h hash.Hash, weight int, face []byte) {
	h.Write(append(strconv.AppendInt(nil, int64(weight), 10), ' '))
	h.Write(binary.LittleEndian.AppendUint64(nil, uint64(len(face))))
	h.Write(face)
}

type mathTextFace struct {
	inner *svgrender.TextFont
}

func (f mathTextFace) MeasureText(text string, size float32) figmath.TextMetrics {
	m := f.inner.MeasureText(text, size)
	return figmath.TextMetrics{Width: m.Width, Ascent: m.Ascent, Descent: m.Descent}
}

func (f mathTextFace) AppendOutline(path []figmath.Segment, text string, size float32) []figmath.Segment {
	in := make([]svgrender.Segment, len(path))
	for i, s := range path {
		in[i] = svgrender.Segment{Op: s.Op, Points: mathPointsTo(s.Points)}
	}
	out := f.inner.AppendOutline(in, text, size)
	res := make([]figmath.Segment, 0, len(out))
	for _, s := range out {
		res = append(res, figmath.Segment{Op: s.Op, Points: mathPointsFrom(s.Points)})
	}
	return res
}

func mathPointsTo(points [3]figmath.Point) [3]svgrender.Point {
	return [3]svgrender.Point{
		{X: points[0].X, Y: points[0].Y},
		{X: points[1].X, Y: points[1].Y},
		{X: points[2].X, Y: points[2].Y},
	}
}

func mathPointsFrom(points [3]svgrender.Point) [3]figmath.Point {
	return [3]figmath.Point{
		{X: points[0].X, Y: points[0].Y},
		{X: points[1].X, Y: points[1].Y},
		{X: points[2].X, Y: points[2].Y},
	}
}
