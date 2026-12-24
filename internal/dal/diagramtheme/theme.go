package diagramtheme

import "strings"

const (
	PaletteNight     = "night"
	PaletteSoftNight = "soft-night"
	PaletteDay       = "day"
	PaletteSoftDay   = "soft-day"
)

type Palette struct {
	Dark       bool
	Canvas     string
	Surface    string
	Tone       string
	Line       string
	Strong     string
	Text       string
	Dim        string
	Faint      string
	AccentText string
}

var palettes = map[string]Palette{
	PaletteNight: {
		Dark:       true,
		Canvas:     "#111113",
		Surface:    "#18191b",
		Tone:       "#212225",
		Line:       "#363a3f",
		Strong:     "#696e77",
		Text:       "#CECDC3",
		Dim:        "#9F9D96",
		Faint:      "#6F6E69",
		AccentText: "#DA702C",
	},
	PaletteSoftNight: {
		Dark:       true,
		Canvas:     "#212225",
		Surface:    "#272a2d",
		Tone:       "#2e3135",
		Line:       "#43484e",
		Strong:     "#777b84",
		Text:       "#CECDC3",
		Dim:        "#9F9D96",
		Faint:      "#6F6E69",
		AccentText: "#EC8B49",
	},
	PaletteDay: {
		Dark:       false,
		Canvas:     "#FFFCF0",
		Surface:    "#E6E4D9",
		Tone:       "#CECDC3",
		Line:       "#B7B5AC",
		Strong:     "#6F6E69",
		Text:       "#100F0F",
		Dim:        "#403E3C",
		Faint:      "#6F6E69",
		AccentText: "#71320D",
	},
	PaletteSoftDay: {
		Dark:       false,
		Canvas:     "#E6E4D9",
		Surface:    "#FFFCF0",
		Tone:       "#CECDC3",
		Line:       "#B7B5AC",
		Strong:     "#6F6E69",
		Text:       "#100F0F",
		Dim:        "#403E3C",
		Faint:      "#6F6E69",
		AccentText: "#71320D",
	},
}

func Resolve(name string, dark bool) (string, Palette) {
	resolved := strings.ToLower(strings.TrimSpace(name))
	switch resolved {
	case PaletteNight, PaletteSoftNight, PaletteDay, PaletteSoftDay:
		return resolved, palettes[resolved]
	}
	if dark {
		return PaletteNight, palettes[PaletteNight]
	}
	return PaletteDay, palettes[PaletteDay]
}
