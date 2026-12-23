package figuremath

import (
	"strconv"
	"strings"
)

func FigureMathTag(label string) string {
	return strings.Replace("tag {label}", "{label}", label, 1)
}

func FigureMathBegin(name string) string {
	return strings.Replace("begin {name}", "{name}", name, 1)
}

func FigureMathEnd(name string) string {
	return strings.Replace("end {name}", "{name}", name, 1)
}

func FigureMathRow(index int) string {
	return strings.Replace("row {index}", "{index}", strconv.Itoa(index+1), 1)
}

func FigureMathPrimes(count int) string {
	return strings.Replace("{count} primes", "{count}", strconv.Itoa(count), 1)
}

func FigureMathRecords(what string) string {
	return strings.Replace("{what} records", "{what}", what, 1)
}

func FigureMathError(message string, start, end int) string {
	return strings.NewReplacer(
		"{message}", message,
		"{start}", strconv.Itoa(start),
		"{end}", strconv.Itoa(end),
	).Replace("{message} (bytes {start} to {end})")
}
