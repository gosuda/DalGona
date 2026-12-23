package figuremath

import "testing"

func TestFigureMathMessages(t *testing.T) {
	cases := []struct {
		got  string
		want string
	}{
		{FigureMathTag("1"), "tag 1"},
		{FigureMathBegin("cases"), "begin cases"},
		{FigureMathEnd("cases"), "end cases"},
		{FigureMathRow(0), "row 1"},
		{FigureMathRow(2), "row 3"},
		{FigureMathPrimes(2), "2 primes"},
		{FigureMathRecords("math constants"), "math constants records"},
		{FigureMathError("unknown command", 3, 7), "unknown command (bytes 3 to 7)"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}
