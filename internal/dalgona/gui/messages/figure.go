package messages

import (
	"fmt"
	"strconv"
	"strings"
)

func FigureResultKindMismatch(kind string) string {
	return strings.Replace("figure result kind {kind} does not match the request", "{kind}", strconv.Quote(kind), 1)
}

func FigureResultDeclares(budget, chunks, limit int) string {
	return strings.NewReplacer(
		"{budget}", strconv.Itoa(budget),
		"{chunks}", strconv.Itoa(chunks),
		"{limit}", strconv.Itoa(limit),
	).Replace("figure result declares {budget} bytes in {chunks} chunks; the limit is {limit} bytes")
}

func FigureCompletionChunks(counted, arrived int) string {
	return strings.NewReplacer(
		"{counted}", strconv.Itoa(counted),
		"{arrived}", strconv.Itoa(arrived),
	).Replace("figure completion counts {counted} chunks but {arrived} arrived")
}

func FigureCompletionBytes(counted, arrived int) string {
	return strings.NewReplacer(
		"{counted}", strconv.Itoa(counted),
		"{arrived}", strconv.Itoa(arrived),
	).Replace("figure completion counts {counted} bytes but {arrived} arrived")
}

func FigureD2LayoutEngineRefused(engine string) string {
	return strings.Replace("D2 layout engine {engine} is refused; native D2 figures use the bundled dagre layout", "{engine}", strconv.Quote(engine), 1)
}

func FigureEngineCloseFailed(err error) string {
	return strings.Replace("; closing the engine runtime also failed: {cause}", "{cause}", fmt.Sprint(err), 1)
}

func FigureLine(line int) string {
	return strings.Replace("line {line}", "{line}", strconv.Itoa(line), 1)
}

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
