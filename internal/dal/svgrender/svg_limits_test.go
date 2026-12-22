package svgrender

import (
	"strings"
	"testing"
)

func TestDecodeExpansionLimits(t *testing.T) {
	repeat := func(element string, count int) string {
		return `<defs>` + element + `<g id="pair"><use href="#item"/><use href="#item"/></g></defs>` + strings.Repeat(`<use href="#pair"/>`, count)
	}
	for _, tc := range []struct{ name, body string }{
		{"flat raster", `<path transform="scale(1 1000000)" fill-rule="evenodd" d="M0 0 H5000"/>`},
		{"text and labels", repeat(`<text id="item">`+strings.Repeat("a", 32768)+`</text>`, 129)},
		{"paths before invalid reference", repeat(`<path id="item" d="M0 0 `+strings.Repeat("H1 H0 ", 1000)+`V1 Z"/>`, 51) + `<use href="#missing"/>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeSVG([]byte(svgDoc(tc.body)), DecodeOptions{Profile: ProfileSVG, Scale: 1})
			if codeOf(err) != FailureLimit {
				t.Fatalf("want limit failure, got %v", err)
			}
		})
	}
	l := decodeRaw(t, svgDoc(repeat(`<text id="item">ok</text>`, 1)))
	if strings.Join(l.Labels, ",") != "ok,ok" {
		t.Fatalf("expanded labels: %q", l.Labels)
	}
}
