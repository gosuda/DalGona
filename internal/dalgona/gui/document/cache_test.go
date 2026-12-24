package document

import "testing"

func TestGeometryKeyCarriesTheShapingVersionAndSeparatesFontsAndInlineBoxes(t *testing.T) {
	d, err := New(Header{Identity: committed(t, "key-parts"), Format: FormatReplica}, "one paragraph\n")
	if err != nil {
		t.Fatal(err)
	}
	key := NewGeometryKey(d, 0, 0)
	if key.Shaping == "" {
		t.Fatal("a new geometry key carries no shaping version")
	}
	if key.Fonts != "" || key.Inline != "" {
		t.Fatalf("a new geometry key already names fonts %q and inline boxes %q", key.Fonts, key.Inline)
	}
	cache := NewCache[int](1 << 10)
	cache.Put(key, 1, 1)
	for name, other := range map[string]GeometryKey{
		"font digest":     {Block: key.Block, Projection: key.Projection, Shaping: key.Shaping, Fonts: "faces-b"},
		"shaping version": {Block: key.Block, Projection: key.Projection, Shaping: key.Shaping + "+1"},
		"inline boxes":    {Block: key.Block, Projection: key.Projection, Shaping: key.Shaping, Inline: "8,6,2;"},
	} {
		if value, ok := cache.Get(other); ok {
			t.Errorf("a key with another %s read geometry %d of the first key", name, value)
		}
	}
	if value, ok := cache.Get(key); !ok || value != 1 {
		t.Fatalf("the first key reads %d, %v, want its own geometry", value, ok)
	}
}
