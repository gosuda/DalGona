package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	"slices"
	"testing"
)

func TestUserItemImagesRoundTrip(t *testing.T) {
	want := Item{Type: KindUser, Text: "look", Images: []ItemImage{
		{Type: "image", URL: "https://example.org/photo.jpg", Mime: "image/jpeg", Bytes: 123, Name: "photo.jpg", AltText: "A hill"},
		{Type: "localImage", Path: "/tmp/map.png", Mime: "image/png", Bytes: 456, Name: "map.png", AltText: "A map"},
	}}
	raw, err := Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got Item
	if err := got.UnmarshalJSONFrom(jsontext.NewDecoder(bytes.NewReader(raw))); err != nil {
		t.Fatal(err)
	}
	if got.Text != want.Text || !slices.Equal(got.Images, want.Images) {
		t.Fatalf("got text %q and images %+v, want %q and %+v", got.Text, got.Images, want.Text, want.Images)
	}
}
