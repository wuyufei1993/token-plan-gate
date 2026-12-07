package inference

import (
	"errors"
	"maps"
	"strings"
	"time"
)

type blockKey struct {
	kind         string
	output, part int64
}

type streamBlock struct {
	index  int
	length int
	closed bool
}

type streamAdapter struct {
	protocol, id, model                       string
	response                                  document
	emit                                      func([]byte)
	created, sequence                         int64
	started, includeUsage, legacy, sawRefusal bool
	blocks                                    map[blockKey]*streamBlock
	blockOrder                                []blockKey
	toolCount                                 int
	pendingArguments                          map[int64]string
}

func newStreamAdapter(protocol, id, model string, request document, emit func([]byte)) *streamAdapter {
	includeUsage, _ := object(request["stream_options"])["include_usage"].(bool)
	return &streamAdapter{
		protocol: protocol, id: id, model: model,
		response: document{}, emit: emit, created: time.Now().Unix(),
		includeUsage: includeUsage, legacy: useLegacyFunctions(request),
		blocks: make(map[blockKey]*streamBlock), pendingArguments: make(map[int64]string),
	}
}

func (a *streamAdapter) chatChunk(delta document, finish, usage any, logprobs []any) {
	choices := []document{}
	if delta != nil {
		choices = append(choices, document{"index": 0, "delta": delta, "finish_reason": finish,
			"logprobs": chatLogprobs(logprobs)})
	}
	chunk := document{"id": a.id, "object": "chat.completion.chunk", "model": a.model, "created": a.created, "choices": choices}
	if a.includeUsage {
		chunk["usage"] = usage
	}
	copyFields(chunk, a.response, "service_tier", "system_fingerprint")
	a.emit(encodeSSE("", chunk))
}

func (a *streamAdapter) anthropic(event string, body document) {
	body["type"] = event
	a.emit(encodeSSE(event, body))
}

func (a *streamAdapter) start() {
	if a.started {
		return
	}
	a.started = true
	if a.protocol == chat {
		a.chatChunk(document{"role": "assistant", "content": ""}, nil, nil, nil)
		return
	}
	a.anthropic("message_start", document{"message": document{
		"id": a.id, "type": "message", "role": "assistant", "model": a.model,
		"content": []document{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": messagesUsage(a.response["usage"]),
	}})
}

func (a *streamAdapter) addBlock(key blockKey, content document) (*streamBlock, bool) {
	if block := a.blocks[key]; block != nil {
		return block, false
	}
	index := len(a.blockOrder)
	if a.protocol == chat {
		index = a.toolCount
	}
	if key.kind == "tool" {
		a.toolCount++
	}
	block := &streamBlock{index: index}
	a.blocks[key] = block
	a.blockOrder = append(a.blockOrder, key)
	if a.protocol == messages {
		a.anthropic("content_block_start", document{"index": index, "content_block": content})
	}
	return block, true
}

func (a *streamAdapter) closeBlock(key blockKey) {
	block := a.blocks[key]
	if block == nil || block.closed {
		return
	}
	block.closed = true
	if a.protocol == messages {
		a.anthropic("content_block_stop", document{"index": block.index})
	}
}

func (a *streamAdapter) chatTool(index int, delta, item document) {
	if a.legacy {
		a.chatChunk(document{"function_call": delta}, nil, nil, nil)
		return
	}
	tool := document{"index": index, "function": delta}
	if item != nil {
		tool["id"], tool["type"] = callID(item), "function"
	}
	a.chatChunk(document{"tool_calls": []document{tool}}, nil, nil, nil)
}

func toolKey(output int64) blockKey {
	return blockKey{kind: "tool", output: output}
}

func (a *streamAdapter) tool(output int64, item document) {
	name := str(item["name"])
	block, added := a.addBlock(toolKey(output), document{"type": "tool_use", "id": callID(item), "name": name, "input": document{}})
	if !added {
		return
	}
	if a.protocol == chat {
		a.chatTool(block.index, document{"name": name, "arguments": ""}, item)
	}
	if pending := a.pendingArguments[output]; pending != "" {
		delete(a.pendingArguments, output)
		a.arguments(output, pending, false)
	}
	a.arguments(output, str(item["arguments"]), true)
}

func blockDelta(block *streamBlock, text string, complete bool) string {
	if block.closed {
		return ""
	}
	if complete {
		text = text[min(len(text), block.length):]
	}
	block.length += len(text)
	return text
}

func (a *streamAdapter) arguments(output int64, text string, complete bool) {
	block := a.blocks[toolKey(output)]
	if block == nil {
		if complete {
			a.pendingArguments[output] = text
		} else {
			a.pendingArguments[output] += text
		}
		return
	}
	text = blockDelta(block, text, complete)
	if text == "" {
		return
	}
	if a.protocol == chat {
		a.chatTool(block.index, document{"arguments": text}, nil)
		return
	}
	a.anthropic("content_block_delta", document{"index": block.index,
		"delta": document{"type": "input_json_delta", "partial_json": text}})
}

func (a *streamAdapter) text(key blockKey, text string, complete bool, logprobs []any) {
	if key.kind == "refusal" {
		a.sawRefusal = true
	}
	if a.protocol == messages && key.kind == "reasoning_content" {
		return
	}
	block, _ := a.addBlock(key, document{"type": "text", "text": ""})
	text = blockDelta(block, text, complete)
	if text == "" {
		return
	}
	if a.protocol == chat {
		a.chatChunk(document{key.kind: text}, nil, nil, logprobs)
		return
	}
	a.anthropic("content_block_delta", document{"index": block.index, "delta": document{"type": "text_delta", "text": text}})
}

func (a *streamAdapter) finishItem(index int64, item document) {
	switch str(item["type"]) {
	case "function_call":
		a.tool(index, item)
		a.arguments(index, defaultString(str(item["arguments"]), "{}"), true)
		a.closeBlock(toolKey(index))
	case "message":
		for partIndex, raw := range list(item["content"]) {
			part := object(raw)
			key := blockKey{output: index, part: int64(partIndex)}
			switch str(part["type"]) {
			case "output_text":
				key.kind = "content"
				a.text(key, str(part["text"]), true, list(part["logprobs"]))
			case "refusal":
				key.kind = "refusal"
				a.text(key, str(part["refusal"]), true, nil)
			default:
				continue
			}
			a.closeBlock(key)
		}
	case "reasoning":
		if a.protocol == chat {
			for partIndex, raw := range list(item["summary"]) {
				part := object(raw)
				if str(part["type"]) == "summary_text" {
					a.text(blockKey{"reasoning_content", index, int64(partIndex)}, str(part["text"]), true, nil)
				}
			}
		}
	}
}

func indexField(data document, name string) (int64, error) {
	value, exists := data[name]
	if !exists {
		return 0, nil
	}
	index, ok := integer(value)
	if !ok || index < 0 {
		return 0, errors.New("invalid Responses " + name)
	}
	return index, nil
}

func (a *streamAdapter) feed(kind string, data document) (bool, error) {
	if sequence, ok := integer(data["sequence_number"]); ok {
		a.sequence = max(a.sequence, sequence)
	}
	if nested := object(data["response"]); nested != nil {
		// Retain usage if an earlier event reported it and the terminal event omits it.
		if ledgerUsage(nested["usage"]) == nil && ledgerUsage(a.response["usage"]) != nil {
			nested["usage"] = a.response["usage"]
		}
		a.response = nested
		if created, ok := integer(nested["created_at"]); ok {
			a.created = created
		}
	}
	switch kind {
	case "error":
		upstreamError := object(data["error"])
		if upstreamError == nil {
			upstreamError = document{"message": data["message"], "code": data["code"], "type": data["type"]}
		}
		a.response["status"], a.response["error"] = "failed", upstreamError
		if a.protocol != responses {
			a.fail(defaultString(str(upstreamError["message"]), "upstream returned a stream error"), upstreamError["code"])
		}
		return true, nil
	case "response.completed", "response.incomplete", "response.failed", "response.cancelled":
		a.response["status"] = strings.TrimPrefix(kind, "response.")
		if a.protocol != responses {
			a.finish()
		}
		return true, nil
	}
	if a.protocol == responses {
		return false, nil
	}

	switch kind {
	case "response.created", "response.in_progress":
		a.start()
	case "response.output_item.added", "response.output_item.done":
		index, err := indexField(data, "output_index")
		if err != nil {
			return false, err
		}
		if item := object(data["item"]); item != nil {
			a.start()
			if kind == "response.output_item.done" {
				a.finishItem(index, item)
			} else if str(item["type"]) == "function_call" {
				a.tool(index, item)
			}
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		index, err := indexField(data, "output_index")
		if err != nil {
			return false, err
		}
		field := "delta"
		complete := kind == "response.function_call_arguments.done"
		if complete {
			field = "arguments"
		}
		text, err := streamedString(data, field)
		if err != nil {
			return false, err
		}
		a.start()
		a.arguments(index, text, complete)
	default:
		if err := a.textEvent(kind, data); err != nil {
			return false, err
		}
	}
	return false, nil
}

func streamedString(data document, field string) (string, error) {
	if !truthy(data[field]) {
		return "", nil
	}
	text, ok := data[field].(string)
	if !ok {
		return "", errors.New("invalid Responses " + field)
	}
	return text, nil
}

func (a *streamAdapter) textEvent(kind string, data document) error {
	base, phase := strings.TrimSuffix(kind, ".done"), "done"
	if base == kind {
		base, phase = strings.TrimSuffix(kind, ".delta"), "delta"
		if base == kind {
			return nil
		}
	}
	var key blockKey
	field, partField := "text", "content_index"
	switch base {
	case "response.output_text":
		key.kind = "content"
	case "response.refusal":
		key.kind, field = "refusal", "refusal"
	case "response.reasoning_summary_text":
		key.kind, partField = "reasoning_content", "summary_index"
	case "response.reasoning_text":
		key.kind = "reasoning_content"
	default:
		return nil
	}
	var err error
	if key.output, err = indexField(data, "output_index"); err != nil {
		return err
	}
	if key.part, err = indexField(data, partField); err != nil {
		return err
	}
	complete := phase == "done"
	if !complete {
		field = "delta"
	}
	text, err := streamedString(data, field)
	if err != nil {
		return err
	}
	a.start()
	a.text(key, text, complete, list(data["logprobs"]))
	if complete {
		a.closeBlock(key)
	}
	return nil
}

func (a *streamAdapter) finish() {
	status, upstreamError := str(a.response["status"]), object(a.response["error"])
	if status == "failed" || status == "cancelled" || upstreamError != nil {
		a.fail(defaultString(str(upstreamError["message"]), "upstream generation did not complete"), upstreamError["code"])
		return
	}
	a.start()
	for i, raw := range list(a.response["output"]) {
		a.finishItem(int64(i), object(raw))
	}
	for _, key := range a.blockOrder {
		a.closeBlock(key)
	}
	reason := terminalReason(a.response, a.protocol, a.legacy, a.toolCount > 0, a.sawRefusal)
	if a.protocol == chat {
		a.chatChunk(document{}, reason, nil, nil)
		if a.includeUsage {
			a.chatChunk(nil, nil, chatUsage(a.response["usage"]), nil)
		}
		a.emit(encodeSSE("", "[DONE]"))
		return
	}
	a.anthropic("message_delta", document{
		"delta": document{"stop_reason": reason, "stop_sequence": nil}, "usage": messagesUsage(a.response["usage"]),
	})
	a.anthropic("message_stop", document{})
}

func (a *streamAdapter) fail(message string, code any) {
	body := protocolError(a.protocol, 502, message, code)
	a.response["error"] = body["error"]
	status := str(a.response["status"])
	if status != "cancelled" {
		a.response["status"] = "failed"
	}
	switch a.protocol {
	case responses:
		response := maps.Clone(a.response)
		response["id"] = defaultString(str(a.response["id"]), a.id)
		response["model"] = defaultString(str(a.response["model"]), a.model)
		response["object"] = "response"
		if !truthy(response["output"]) {
			response["output"] = []document{}
		}
		a.emit(encodeSSE("response.failed", document{
			"type": "response.failed", "sequence_number": a.sequence + 1, "response": response,
		}))
	case chat:
		a.emit(encodeSSE("", body))
		a.emit(encodeSSE("", "[DONE]"))
	case messages:
		a.emit(encodeSSE("error", body))
	}
}
