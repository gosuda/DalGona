package platform

import (
	"github.com/gosuda/dalgona/internal/fontfaces"
)

var MathFontData = fontfaces.MathFontData

var FacesDigest = fontfaces.FacesDigest

func MathTextFaceData() [][]byte {
	data, err := fontfaces.MathTextFaces()
	if err != nil {
		panic(err)
	}
	return data
}
