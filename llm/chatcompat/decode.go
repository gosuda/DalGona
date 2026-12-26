package chatcompat

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"

	model "github.com/gosuda/dalgona/llm"
)

var errTerminalEvent = errors.New("chatcompat: terminal response event")

type responseState struct {
	stream          *model.EventStream
	calls           map[int]*model.ToolCall
	order           []int
	idIndexes       map[string]int
	nextIndex       int
	freeform        map[string]bool
	pendingUsage    model.Usage
	hasPendingUsage bool
	usageCommitted  bool
	sawTool         bool
	sawContent      bool
	done            bool
	stopReason      string
	errorBody       []byte
}

type responseEvent struct {
	Choices  []choice
	Usage    usage
	HasUsage bool
	Error    *model.ProviderError
}

type choice struct {
	Index    int
	Delta    delta
	Finish   string
	Usage    usage
	HasUsage bool
}

type delta struct {
	Content          string
	ReasoningContent string
	Reasoning        string
	ReasoningText    string
	ToolCalls        []toolDelta
}

type toolDelta struct {
	Index    int
	HasIndex bool
	ID       string
	Function callFunction
	Custom   customFunction
}

type callFunction struct {
	Name      string
	Arguments jsontext.Value
}

type customFunction struct {
	Name  string
	Input string
}

type usage struct {
	Prompt          int
	Completion      int
	CacheRead       int
	CacheWrite      int
	cacheReadSource cacheSource
}

func (s *responseState) consume(ctx context.Context, gate *model.StartGate, body io.ReadCloser, options model.RetryOptions) model.AttemptResult {
	err := gate.ConsumeSSE(ctx, body, s.stream.Timers(), options.IdleTimeout, s.handle)
	if errors.Is(err, errTerminalEvent) {
		err = nil
	}
	if err == nil {
		err = s.finish()
	}
	return model.AttemptResult{Status: 200, SawTool: s.sawTool, SawContent: s.sawContent, Body: s.errorBody, Err: err}
}

func (s *responseState) handle(_, data []byte) error {
	if bytes.Equal(data, []byte("[DONE]")) {
		if err := s.validateComplete(); err != nil {
			return s.fail(data, err)
		}
		return errTerminalEvent
	}
	value, err := decodeResponseEvent(data)
	if err == nil {
		err = s.dispatch(value)
	}
	if err != nil {
		return s.fail(data, err)
	}
	return nil
}

func (s *responseState) dispatch(value responseEvent) error {
	if value.Error != nil {
		return errors.New("chatcompat: " + value.Error.Code + ": " + value.Error.Message)
	}
	if value.HasUsage {
		s.recordUsage(value.Usage.normalized())
	} else if len(value.Choices) != 0 && value.Choices[0].HasUsage {
		s.recordUsage(value.Choices[0].Usage.normalized())
	}
	if len(value.Choices) == 0 {
		return nil
	}
	return s.handleChoice(value.Choices[0])
}

func (s *responseState) recordUsage(u model.Usage) {
	if s.usageCommitted {
		s.stream.Emit(u)
		return
	}
	s.pendingUsage = u
	s.hasPendingUsage = true
}

func (s *responseState) flushPendingUsage() {
	if s.hasPendingUsage {
		s.hasPendingUsage = false
		s.stream.Emit(s.pendingUsage)
	}
}

func (s *responseState) commitUsage() {
	s.usageCommitted = true
	s.flushPendingUsage()
}

func (s *responseState) handleChoice(choice choice) error {
	if choice.Delta.Content != "" {
		s.commitUsage()
		s.sawContent = true
		s.stream.Emit(model.TextDelta{Text: choice.Delta.Content})
	}
	if reasoning := choice.Delta.reasoning(); reasoning != "" {
		s.commitUsage()
		s.sawContent = true
		s.stream.Emit(model.ReasoningDelta{Text: reasoning})
	}
	for _, call := range choice.Delta.ToolCalls {
		if err := s.applyToolDelta(call); err != nil {
			return err
		}
	}
	if choice.Finish == "" {
		return nil
	}
	reason, err := chatcompatStopReason(choice.Finish)
	if err != nil {
		return err
	}
	if err := s.emitCalls(); err != nil {
		return err
	}
	s.done = true
	s.stopReason = reason
	return nil
}

func (d delta) reasoning() string {
	if d.ReasoningContent != "" {
		return d.ReasoningContent
	}
	if d.Reasoning != "" {
		return d.Reasoning
	}
	return d.ReasoningText
}

func chatcompatStopReason(reason string) (string, error) {
	switch reason {
	case "stop", "end":
		return "stop", nil
	case "length":
		return "length", nil
	case "function_call", "tool_calls":
		return "toolUse", nil
	default:
		return "", errors.New("chatcompat: provider finish_reason: " + reason)
	}
}

func deltaToolName(value toolDelta) (string, error) {
	if !sameOrEmpty(value.Function.Name, value.Custom.Name) {
		return "", fmt.Errorf("chatcompat: conflicting tool names %q and %q", value.Function.Name, value.Custom.Name)
	}
	if value.Function.Name != "" {
		return value.Function.Name, nil
	}
	return value.Custom.Name, nil
}

func sameOrEmpty(existing, next string) bool {
	return existing == "" || next == "" || existing == next
}

func (s *responseState) checkToolSlot(index int, id, name string) error {
	if index < 0 {
		return fmt.Errorf("chatcompat: invalid tool call index %d", index)
	}
	if id != "" {
		if bound, ok := s.idIndexes[id]; ok && bound != index {
			return fmt.Errorf("chatcompat: tool call id %q moved from index %d to %d", id, bound, index)
		}
	}
	return checkSlotMatch(index, s.calls[index], id, name)
}

func checkSlotMatch(index int, call *model.ToolCall, id, name string) error {
	if call == nil {
		return nil
	}
	if !sameOrEmpty(call.ID, id) {
		return fmt.Errorf("chatcompat: tool call index %d conflicting ids %q and %q", index, call.ID, id)
	}
	if !sameOrEmpty(call.Name, name) {
		return fmt.Errorf("chatcompat: tool call index %d conflicting names %q and %q", index, call.Name, name)
	}
	return nil
}

func (s *responseState) bindToolSlot(index int, id, name string) *model.ToolCall {
	if s.calls == nil {
		s.calls = make(map[int]*model.ToolCall)
	}
	call := s.calls[index]
	if call == nil {
		call = &model.ToolCall{}
		s.calls[index] = call
		s.order = append(s.order, index)
	}
	if id != "" {
		if s.idIndexes == nil {
			s.idIndexes = make(map[string]int)
		}
		s.idIndexes[id] = index
		call.ID = id
	}
	if name != "" {
		call.Name = name
	}
	return call
}

func (s *responseState) applyToolDelta(value toolDelta) error {
	name, err := deltaToolName(value)
	if err != nil {
		return err
	}
	index := s.toolIndex(value)
	if err := s.checkToolSlot(index, value.ID, name); err != nil {
		return err
	}
	call := s.bindToolSlot(index, value.ID, name)
	call.Args = append(call.Args, value.Function.Arguments...)
	if value.Custom.Input != "" {
		call.Freeform = true
		call.Args = append(call.Args, value.Custom.Input...)
	}
	s.sawTool = true
	return nil
}

func (s *responseState) toolIndex(value toolDelta) int {
	if value.HasIndex {
		if value.Index >= 0 {
			s.nextIndex = max(s.nextIndex, value.Index+1)
		}
		return value.Index
	}
	if index, ok := s.idIndexes[value.ID]; ok {
		return index
	}
	index := s.nextIndex
	s.nextIndex++
	return index
}

func (s *responseState) emitCalls() error {
	for _, index := range s.order {
		if err := s.finishCall(s.calls[index]); err != nil {
			return err
		}
	}
	if len(s.order) != 0 {
		s.commitUsage()
	}
	for _, index := range s.order {
		s.stream.Emit(*s.calls[index])
	}
	s.calls = nil
	s.order = nil
	s.idIndexes = nil
	s.nextIndex = 0
	return nil
}

func (s *responseState) finishCall(call *model.ToolCall) error {
	if call.Name == "" {
		return errors.New("chatcompat: tool call missing name")
	}
	if s.freeform[call.Name] || call.Freeform {
		input, err := model.DecodeFreeformInput(call.Args)
		if err != nil && !call.Freeform {
			return fmt.Errorf("chatcompat: tool %s freeform input: %w", call.Name, err)
		}
		if err == nil {
			call.Args = input
		}
		call.Freeform = true
		return nil
	}
	if len(bytes.TrimSpace(call.Args)) == 0 {
		call.Args = jsontext.Value(`{}`)
	}
	if !call.Args.IsValid() {
		return fmt.Errorf("chatcompat: tool %s arguments are invalid JSON", call.Name)
	}
	return nil
}

func (s *responseState) fail(data []byte, err error) error {
	s.errorBody = bytes.Clone(data)
	return err
}

func (s *responseState) validateComplete() error {
	if !s.done {
		return errors.New("chatcompat: stream ended without a finish reason")
	}
	if len(s.calls) != 0 {
		return errors.New("chatcompat: stream completed with unfinished tool calls")
	}
	return nil
}

func (s *responseState) finish() error {
	if err := s.validateComplete(); err != nil {
		return err
	}
	s.flushPendingUsage()
	s.stream.Emit(model.Done{StopReason: s.stopReason})
	return nil
}

func (u usage) normalized() model.Usage {
	return model.Usage{
		Input:      max(u.Prompt-u.CacheRead-u.CacheWrite, 0),
		Output:     u.Completion,
		CacheRead:  u.CacheRead,
		CacheWrite: u.CacheWrite,
	}
}

func decodeResponseEvent(data []byte) (responseEvent, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data))
	var value responseEvent
	err := model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "choices":
			err = readChoices(decoder, &value.Choices)
		case "usage":
			err = readOptionalUsage(decoder, &value.Usage, &value.HasUsage)
		case "error":
			value.Error, err = model.ReadProviderError(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
	if err != nil {
		return value, err
	}
	if err := model.RequireJSONEOF(decoder); err != nil {
		return value, err
	}
	return value, nil
}

func readOptionalUsage(decoder *jsontext.Decoder, target *usage, present *bool) error {
	if decoder.PeekKind() == 'n' {
		return decoder.SkipValue()
	}
	err := readUsage(decoder, target)
	if err == nil {
		*present = true
	}
	return err
}

func readChoices(decoder *jsontext.Decoder, choices *[]choice) error {
	return model.ReadArrayItems(decoder, func(index int) error {
		if index != 0 {
			return decoder.SkipValue()
		}
		var value choice
		if err := readChoice(decoder, &value); err != nil {
			return err
		}
		*choices = append(*choices, value)
		return nil
	})
}

func readChoice(decoder *jsontext.Decoder, choice *choice) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "index":
			choice.Index, err = model.ReadInt(decoder)
		case "delta":
			err = readDelta(decoder, &choice.Delta)
		case "finish_reason":
			err = model.ReadNullableString(decoder, &choice.Finish)
		case "usage":
			err = readOptionalUsage(decoder, &choice.Usage, &choice.HasUsage)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
}

func readDelta(decoder *jsontext.Decoder, delta *delta) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "content":
			err = model.ReadNullableString(decoder, &delta.Content)
		case "reasoning_content":
			err = readReasoningString(decoder, &delta.ReasoningContent)
		case "reasoning":
			err = readReasoningString(decoder, &delta.Reasoning)
		case "reasoning_text":
			err = readReasoningString(decoder, &delta.ReasoningText)
		case "tool_calls":
			err = readToolDeltas(decoder, &delta.ToolCalls)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
}

func readReasoningString(decoder *jsontext.Decoder, target *string) error {
	if decoder.PeekKind() != '"' {
		return decoder.SkipValue()
	}
	return model.ReadNullableString(decoder, target)
}

func readToolDeltas(decoder *jsontext.Decoder, calls *[]toolDelta) error {
	return model.ReadArrayItems(decoder, func(_ int) error {
		var value toolDelta
		err := model.ReadObjectFields(decoder, func(key string) error {
			return readToolDeltaField(decoder, key, &value)
		})
		if err == nil {
			*calls = append(*calls, value)
		}
		return err
	})
}

func readToolDeltaField(decoder *jsontext.Decoder, key string, value *toolDelta) error {
	var err error
	switch key {
	case "index":
		value.HasIndex = true
		value.Index, err = model.ReadInt(decoder)
	case "id":
		value.ID, err = model.ReadString(decoder)
	case "function":
		err = readCallFunction(decoder, &value.Function)
	case "custom":
		err = readCustomFunction(decoder, &value.Custom)
	default:
		err = decoder.SkipValue()
	}
	return err
}

func readCallFunction(decoder *jsontext.Decoder, function *callFunction) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "name":
			function.Name, err = model.ReadString(decoder)
		case "arguments":
			function.Arguments, err = readToolArguments(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
}

func readToolArguments(decoder *jsontext.Decoder) (jsontext.Value, error) {
	if decoder.PeekKind() == 'n' {
		return nil, decoder.SkipValue()
	}
	if decoder.PeekKind() == '"' {
		value, err := model.ReadString(decoder)
		return jsontext.Value(value), err
	}
	return model.ReadValue(decoder)
}

func readCustomFunction(decoder *jsontext.Decoder, function *customFunction) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "name":
			function.Name, err = model.ReadString(decoder)
		case "input":
			function.Input, err = model.ReadString(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
}

func readUsage(decoder *jsontext.Decoder, usage *usage) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "prompt_tokens":
			usage.Prompt, err = model.ReadInt(decoder)
		case "completion_tokens":
			usage.Completion, err = model.ReadInt(decoder)
		case "prompt_cache_hit_tokens":
			err = readCacheRead(decoder, usage, cacheFromPromptHit)
		case "cached_tokens":
			err = readCacheRead(decoder, usage, cacheFromCachedTokens)
		case "prompt_tokens_details":
			err = readPromptUsage(decoder, usage)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
}

func readPromptUsage(decoder *jsontext.Decoder, usage *usage) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "cached_tokens":
			err = readCacheRead(decoder, usage, cacheFromDetails)
		case "cache_write_tokens":
			usage.CacheWrite, err = model.ReadInt(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
}

type cacheSource uint8

const (
	cacheFromCachedTokens cacheSource = iota + 1
	cacheFromPromptHit
	cacheFromDetails
)

func readCacheRead(decoder *jsontext.Decoder, usage *usage, source cacheSource) error {
	value, err := model.ReadInt(decoder)
	if err == nil && source >= usage.cacheReadSource {
		usage.CacheRead = value
		usage.cacheReadSource = source
	}
	return err
}
