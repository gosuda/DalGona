package document

import (
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func ControlEscape(r rune) (string, bool) {
	switch {
	case r == '\n' || r == '\t':
		return "", false
	case r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f || textinput.IsLineBreak(r) || IsBidiControl(r):
		return "<U+" + Hex4(r) + ">", true
	}
	return "", false
}

func IsBidiControl(r rune) bool {
	switch {
	case r == 0x061c:
		return true
	case r >= 0x200e && r <= 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

func Hex4(r rune) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[r>>12&0xf], digits[r>>8&0xf], digits[r>>4&0xf], digits[r&0xf]})
}

func SanitizeText(text string) string {
	return string(AppendSanitized(nil, []byte(text)))
}

func AppendSanitized(dst, src []byte) []byte {
	start := 0
	for i := 0; i < len(src); {
		if size := verbatimLen(src[i:]); size > 0 {
			i += size
			continue
		}
		dst = append(dst, src[start:i]...)
		dst, i = appendReplaced(dst, src, i)
		start = i
	}
	return append(dst, src[start:]...)
}

func verbatimLen(src []byte) int {
	c := src[0]
	switch {
	case c >= ' ' && c < 0x7f || c == '\n' || c == '\t':
		return 1
	case c < utf8.RuneSelf:
		return 0
	}
	r, size := utf8.DecodeRune(src)
	if r == utf8.RuneError && size == 1 {
		return 0
	}
	if _, ok := ControlEscape(r); ok {
		return 0
	}
	return size
}

func appendReplaced(dst, src []byte, i int) ([]byte, int) {
	switch {
	case src[i] == 0x1b:
		return dst, SkipEscapeSequence(src, i)
	case src[i] == '\r' && i+1 < len(src) && src[i+1] == '\n':
		return dst, i + 1
	}
	r, size := utf8.DecodeRune(src[i:])
	if r == utf8.RuneError && size == 1 {
		return utf8.AppendRune(dst, utf8.RuneError), i + 1
	}
	esc, _ := ControlEscape(r)
	return append(dst, esc...), i + size
}

func SkipEscapeSequence(text []byte, i int) int {
	i++
	if i >= len(text) {
		return i
	}
	switch text[i] {
	case '[':
		return skipCSI(text, i)
	case ']', 'P', 'X', '^', '_':
		return skipStringSequence(text, i)
	default:
		return skipShortEscape(text, i)
	}
}

func skipCSI(text []byte, i int) int {
	for i++; i < len(text) && (text[i] < 0x40 || text[i] > 0x7e); i++ {
	}
	if i < len(text) {
		i++
	}
	return i
}

func skipStringSequence(text []byte, i int) int {
	if end, ok := StringEnd(text, i+1); ok {
		return end
	}
	return len(text)
}

func skipShortEscape(text []byte, i int) int {
	for ; i < len(text) && text[i] >= 0x20 && text[i] <= 0x2f; i++ {
	}
	return min(i+1, len(text))
}

func StringEnd(buf []byte, j int) (int, bool) {
	for ; j < len(buf); j++ {
		if buf[j] == 0x07 {
			return j + 1, true
		}
		if j+1 < len(buf) && StringTerminator(buf[j], buf[j+1]) {
			return j + 2, true
		}
	}
	return 0, false
}

func StringTerminator(first, second byte) bool {
	return first == 0x1b && second == 0x5c || first == 0xc2 && second == 0x9c
}

func DecodeControlReferences(text string) string {
	if !strings.Contains(text, "&#") {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] == '&' && i+2 < len(text) && text[i+1] == '#' {
			if r, end, ok := controlReference(text, i); ok {
				out.WriteRune(r)
				i = end
				continue
			}
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func controlReference(text string, at int) (rune, int, bool) {
	base, digits, ok := referenceDigits(text, at)
	if !ok {
		return 0, 0, false
	}
	value, i, ok := scanDigits(text, digits, base)
	if !ok || i >= len(text) || text[i] != ';' {
		return 0, 0, false
	}
	if value < 0 || value > utf8.MaxRune {
		return 0, 0, false
	}
	r := rune(value)
	if _, control := ControlEscape(r); !control {
		return 0, 0, false
	}
	return r, i + 1, true
}

func referenceDigits(text string, at int) (int, int, bool) {
	i := at + 2
	base := 10
	if i < len(text) && (text[i] == 'x' || text[i] == 'X') {
		base = 16
		i++
	}
	return base, i, true
}

func scanDigits(text string, start, base int) (int, int, bool) {
	i := start
	value := 0
	for i < len(text) && i-start < 8 {
		digit := digitValue(text[i], base)
		if digit < 0 {
			break
		}
		value = value*base + digit
		i++
	}
	return value, i, i > start
}

func digitValue(c byte, base int) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case base == 16 && c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case base == 16 && c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
