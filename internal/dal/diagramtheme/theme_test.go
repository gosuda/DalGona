package diagramtheme

import "testing"

func TestResolveKnownPalettes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		pal  Palette
		dark bool
	}{
		{
			name: PaletteNight,
			dark: false,
			pal: Palette{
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
		},
		{
			name: PaletteSoftNight,
			dark: false,
			pal: Palette{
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
		},
		{
			name: PaletteDay,
			dark: true,
			pal: Palette{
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
		},
		{
			name: PaletteSoftDay,
			dark: true,
			pal: Palette{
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
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotName, got := Resolve(tc.name, tc.dark)
			if gotName != tc.name || got != tc.pal {
				t.Fatalf("Resolve(%q, %v) = %q, %+v, want %q, %+v", tc.name, tc.dark, gotName, got, tc.name, tc.pal)
			}
		})
	}
}

func TestResolveUnknownFallsBackOnDark(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dark bool
		want string
	}{
		{name: "unknown", dark: true, want: PaletteNight},
		{name: "unknown", dark: false, want: PaletteDay},
		{name: "", dark: true, want: PaletteNight},
		{name: "", dark: false, want: PaletteDay},
	}
	for _, tc := range tests {
		gotName, got := Resolve(tc.name, tc.dark)
		if gotName != tc.want || got.Dark != tc.dark || got != palettes[tc.want] {
			t.Fatalf("Resolve(%q, %v) = %q, %+v, want %q dark=%v", tc.name, tc.dark, gotName, got, tc.want, tc.dark)
		}
	}
}

func TestResolveTrimsCaseAndSpace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dark bool
		want string
	}{
		{name: "  Night  ", dark: false, want: PaletteNight},
		{name: "\tSOFT-NIGHT\n", dark: false, want: PaletteSoftNight},
		{name: " Day ", dark: true, want: PaletteDay},
		{name: "  Soft-Day\t", dark: true, want: PaletteSoftDay},
	}
	for _, tc := range tests {
		gotName, got := Resolve(tc.name, tc.dark)
		if gotName != tc.want || got != palettes[tc.want] {
			t.Fatalf("Resolve(%q, %v) = %q, %+v, want %q, %+v", tc.name, tc.dark, gotName, got, tc.want, palettes[tc.want])
		}
	}
}
