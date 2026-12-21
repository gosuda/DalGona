package rpcserver

import (
	"bytes"
	"encoding/json/jsontext"
	"reflect"
	"testing"
)

func TestReadPlainScalarKinds(t *testing.T) {
	t.Parallel()
	got, err := readPlain(jsontext.NewDecoder(bytes.NewReader([]byte(`{"q":"5","i":5,"f":1.5,"b":true}`))))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"q": "5", "i": int64(5), "f": 1.5, "b": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readPlain = %#v", got)
	}
}
