package document

import "github.com/gosuda/dalgona/internal/dalgona/gui/messages"

const (
	MaxMarkdownBytes     = 4 << 20
	MaxMarkdownLineBytes = 64 << 10
	MaxNesting           = 32
	MaxRowBytes          = 64 << 10
	MaxCopyBytes         = 32 << 20
	MaxFindResults       = 10_000
	ResidentSourceBudget = 32 << 20
	GeometryBudget       = 64 << 20
	PageBytes            = 1 << 20
	FollowDistance       = 32
	MaxDragScrollSpeed   = 1600
)

type Limit uint8

const (
	LimitMarkdownBytes Limit = iota + 1
	LimitMarkdownLine
	LimitNesting
	LimitRow
	LimitFindResults
)

type Diagnostic struct {
	Span    Span
	Limit   Limit
	Message string
}

func rowDiagnostic(at Span) Diagnostic {
	return Diagnostic{
		Span:    at,
		Limit:   LimitRow,
		Message: messages.DocumentRow(at.Start, MaxRowBytes),
	}
}
