package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	"testing"
)

func TestReadIntKinds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in      string
		want    int
		wantErr bool
	}{
		{in: `5`, want: 5},
		{in: `null`, want: 0},
		{in: `"5"`, wantErr: true},
		{in: `true`, wantErr: true},
		{in: `1.5`, wantErr: true},
	} {
		got, err := ReadInt(jsontext.NewDecoder(bytes.NewReader([]byte(tc.in))))
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("ReadInt(%s) = %d, %v", tc.in, got, err)
		}
	}
}
