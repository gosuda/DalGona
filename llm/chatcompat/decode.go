package chatcompat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"

	model "github.com/gosuda/dalgona/llm"
)

var errTerminalEvent = errors.New("chatcompat: terminal response event")

type responseState struct {
	stream         *model.EventStream
	usage          usage
	usagePending   bool
	usageCommitted bool
	calls          map[int]*model.ToolCall
	order          []int
	idIndexes      map[string]int
	nextIndex      int
	freeform       map[string]bool
	sawTool        bool
	sawContent     bool
	stopReason     string
	errorBody      []byte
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
	Prompt          count
	Completion      count
	CacheRead       count
	CacheWrite      count
	cacheReadSource cacheSource
}

type count struct {
	value    int
	reported bool
}

func (s *responseState) consume(ctx context.Context, gate *model.StartGate, body io.ReadCloser, options model.RetryOptions) model.AttemptResult {
	err := gate.ConsumeSSE(ctx, body, s.stream.Timers(), options.IdleTimeout, s.handle)
	if errors.Is(err, errTerminalEvent) {
		err = nil
	} else if err == nil {
		err = s.finish()
	}
	return model.AttemptResult{Status: 200, SawTool: s.sawTool, SawContent: s.sawContent, Body: s.errorBody, Err: err}
}

func (s *responseState) handle(_, data []byte) error {
	if bytes.Equal(data, []byte("[DONE]")) {
		if err := s.finish(); err != nil {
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
		s.recordUsage(value.Usage)
	} else if len(value.Choices) != 0 && value.Choices[0].HasUsage {
		s.recordUsage(value.Choices[0].Usage)
	}
	if len(value.Choices) == 0 {
		return nil
	}
	if s.stopReason != "" {
		return value.Choices[0].validateTrailer(s.stopReason)
	}
	return s.handleChoice(value.Choices[0])
}

func (s *responseState) recordUsage(next usage) {
	s.usage.merge(next)
	if s.usageCommitted {
		s.stream.Emit(s.usage.normalized())
		return
	}
	s.usagePending = true
}

func (s *responseState) commitUsage() {
	s.usageCommitted = true
	if s.usagePending {
		s.usagePending = false
		s.stream.Emit(s.usage.normalized())
	}
}

func (c choice) validateTrailer(stopReason string) error {
	if len(c.Delta.ToolCalls) != 0 {
		return errors.New("chatcompat: stream completed with unfinished tool calls")
	}
	if c.Delta.Content != "" || c.Delta.reasoning() != "" {
		return errors.New("chatcompat: unexpected content after finish_reason")
	}
	if c.Finish == "" {
		return nil
	}
	repeated, err := chatcompatStopReason(c.Finish)
	if err != nil {
		return err
	}
	if repeated != stopReason {
		return fmt.Errorf("chatcompat: finish_reason changed from %s to %s", stopReason, repeated)
	}
	return nil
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

func (s *responseState) applyToolDelta(value toolDelta) error {
	s.sawTool = true
	index, err := s.toolIndex(value)
	if err != nil {
		return err
	}
	if conflictingToolField(value.Function.Name, value.Custom.Name) {
		return fmt.Errorf("chatcompat: conflicting function and custom names at tool index %d", index)
	}
	call := s.tool(index)
	if conflictingToolField(call.ID, value.ID) {
		return fmt.Errorf("chatcompat: conflicting IDs at tool index %d", index)
	}
	name := cmp.Or(value.Function.Name, value.Custom.Name)
	if conflictingToolField(call.Name, name) {
		return fmt.Errorf("chatcompat: conflicting names at tool index %d", index)
	}
	if call.ID == "" && value.ID != "" {
		if s.idIndexes == nil {
			s.idIndexes = make(map[string]int)
		}
		call.ID = value.ID
		s.idIndexes[value.ID] = index
	}
	call.Name = cmp.Or(call.Name, name)
	call.Args = append(call.Args, value.Function.Arguments...)
	if value.Custom.Input != "" {
		call.Freeform = true
		call.Args = append(call.Args, value.Custom.Input...)
	}
	return nil
}

func conflictingToolField(bound, incoming string) bool {
	return bound != "" && incoming != "" && bound != incoming
}

func (s *responseState) tool(index int) *model.ToolCall {
	if s.calls == nil {
		s.calls = make(map[int]*model.ToolCall)
	}
	if s.calls[index] == nil {
		s.calls[index] = &model.ToolCall{}
		s.order = append(s.order, index)
	}
	return s.calls[index]
}

func (s *responseState) toolIndex(value toolDelta) (int, error) {
	if value.Index < 0 {
		return 0, fmt.Errorf("chatcompat: invalid tool call index %d", value.Index)
	}
	if index, ok := s.idIndexes[value.ID]; ok {
		if value.HasIndex && value.Index != index {
			return 0, fmt.Errorf("chatcompat: same tool ID at indices %d and %d", index, value.Index)
		}
		return index, nil
	}
	if value.HasIndex {
		s.nextIndex = max(s.nextIndex, value.Index+1)
		return value.Index, nil
	}
	index := s.nextIndex
	s.nextIndex++
	return index, nil
}

func (s *responseState) emitCalls() error {
	for _, index := range s.order {
		call := s.calls[index]
		if call.Name == "" {
			return fmt.Errorf("chatcompat: missing name at tool index %d", index)
		}
		if err := s.finishCall(call); err != nil {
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
	return nil
}

func (s *responseState) finishCall(call *model.ToolCall) error {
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

func (s *responseState) finish() error {
	if s.stopReason == "" {
		return errors.New("chatcompat: stream ended without a finish reason")
	}
	s.commitUsage()
	s.stream.Emit(model.Done{StopReason: s.stopReason})
	return nil
}

func (u *usage) merge(next usage) {
	u.Prompt.merge(next.Prompt)
	u.Completion.merge(next.Completion)
	u.CacheRead.merge(next.CacheRead)
	u.CacheWrite.merge(next.CacheWrite)
}

func (c *count) merge(next count) {
	if next.reported {
		*c = next
	}
}

func (u usage) normalized() model.Usage {
	return model.Usage{
		Input:      max(u.Prompt.value-u.CacheRead.value-u.CacheWrite.value, 0),
		Output:     u.Completion.value,
		CacheRead:  u.CacheRead.value,
		CacheWrite: u.CacheWrite.value,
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
			value.HasUsage, err = readOptionalUsage(decoder, &value.Usage)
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
			choice.HasUsage, err = readOptionalUsage(decoder, &choice.Usage)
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

func readOptionalUsage(decoder *jsontext.Decoder, usage *usage) (bool, error) {
	if decoder.PeekKind() == 'n' {
		return false, decoder.SkipValue()
	}
	return true, readUsage(decoder, usage)
}

func readUsage(decoder *jsontext.Decoder, usage *usage) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		var err error
		switch key {
		case "prompt_tokens":
			err = readCount(decoder, &usage.Prompt)
		case "completion_tokens":
			err = readCount(decoder, &usage.Completion)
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
			err = readCount(decoder, &usage.CacheWrite)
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
	var next count
	err := readCount(decoder, &next)
	if next.reported && source >= usage.cacheReadSource {
		usage.CacheRead = next
		usage.cacheReadSource = source
	}
	return err
}

func readCount(decoder *jsontext.Decoder, target *count) error {
	if decoder.PeekKind() == 'n' {
		return decoder.SkipValue()
	}
	value, err := model.ReadInt(decoder)
	*target = count{value: value, reported: true}
	return err
}
