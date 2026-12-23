package rpc

import "errors"

const (
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	CodeNotAvailable   = -32001
	codeParseError     = -32700
)

func Refused(err error) bool {
	coded, ok := errors.AsType[*RPCError](err)
	return ok && (coded.Code == CodeInvalidParams || coded.Code == CodeInvalidRequest)
}
