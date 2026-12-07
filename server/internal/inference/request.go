package inference

import (
	"encoding/json"
	"maps"
	"strings"
)

func (f *requestFields) chatRequest(body document) document {
	if n := body["n"]; n != nil {
		number, _ := n.(json.Number)
		value, err := number.Float64()
		if err != nil || value != 1 {
			f.invalid("n must be 1 for a Responses upstream")
		}
	}
	modalities, validModalities := body["modalities"].([]any)
	if truthy(body["logit_bias"]) || truthy(body["presence_penalty"]) || truthy(body["frequency_penalty"]) ||
		truthy(body["stop"]) || body["seed"] != nil || truthy(body["audio"]) ||
		(body["modalities"] != nil && (!validModalities || !(len(modalities) == 0 || len(modalities) == 1 && str(modalities[0]) == "text"))) {
		f.invalid("one or more Chat options have no equivalent in the Responses protocol")
	}

	input := f.chatInput(f.list(body["messages"], "messages"))
	if len(input) == 0 {
		f.invalid("messages must contain at least one input item")
	}
	result := document{"input": input}
	copyFields(result, body, "temperature", "top_p", "parallel_tool_calls", "service_tier", "store", "metadata",
		"prompt_cache_key", "prompt_cache_retention", "safety_identifier")
	if body["max_completion_tokens"] != nil || body["max_tokens"] != nil {
		tokens := body["max_completion_tokens"]
		if !truthy(tokens) {
			tokens = body["max_tokens"]
		}
		result["max_output_tokens"] = tokens
	}
	if effort := body["reasoning_effort"]; effort != nil {
		result["reasoning"] = document{"effort": effort}
	}
	if truthy(body["user"]) && result["safety_identifier"] == nil {
		result["safety_identifier"] = body["user"]
	}
	if truthy(body["logprobs"]) {
		result["include"] = []string{"message.output_text.logprobs"}
		copyFields(result, body, "top_logprobs")
	}

	var tools []document
	for _, raw := range f.optionalList(body["tools"], "tools") {
		tool := f.object(raw, "tool")
		if str(tool["type"]) != "function" {
			f.invalid("only Chat function tools are supported")
		}
		tools = append(tools, f.object(tool["function"], "tool function"))
	}
	for _, raw := range f.optionalList(body["functions"], "functions") {
		tools = append(tools, f.object(raw, "function"))
	}
	if len(tools) != 0 {
		convertedTools := make([]document, 0, len(tools))
		for _, tool := range tools {
			converted := document{"type": "function", "strict": option(tool, "strict", false)}
			maps.Copy(converted, tool)
			converted["type"] = "function"
			convertedTools = append(convertedTools, converted)
		}
		result["tools"] = convertedTools
	}
	choice := option(body, "tool_choice", body["function_call"])
	if choiceObject, ok := choice.(document); ok {
		function := f.object(option(choiceObject, "function", choiceObject), "tool choice function")
		choice = document{"type": "function", "name": f.string(function["name"], "tool choice name")}
	}
	if choice != nil {
		result["tool_choice"] = choice
	}
	if truthy(body["response_format"]) {
		format := f.object(body["response_format"], "response_format")
		if str(format["type"]) == "json_schema" {
			schema := document{"type": "json_schema"}
			maps.Copy(schema, f.object(format["json_schema"], "json_schema"))
			schema["type"] = "json_schema"
			format = schema
		}
		result["text"] = document{"format": format}
	}
	return result
}

func (f *requestFields) chatInput(messages []any) []document {
	var items []document
	lastFunction := map[string]string{}
	for _, raw := range messages {
		msg := f.object(raw, "message")
		role := str(msg["role"])
		content := msg["content"]
		switch role {
		case "tool", "function":
			id := str(msg["tool_call_id"])
			if id == "" {
				id = lastFunction[str(msg["name"])]
			}
			if id == "" {
				f.invalid("tool messages require a tool_call_id")
			}
			if parts, ok := content.([]any); ok {
				content = toolOutput(f.chatParts(parts, "user"))
			} else {
				content = f.string(content, "tool content")
			}
			items = append(items, document{"type": "function_call_output", "call_id": id, "output": content})
			continue
		case "developer", "system", "user", "assistant":
		default:
			f.invalid("unsupported message role: %q", role)
		}
		if parts, ok := content.([]any); ok {
			content = f.chatParts(parts, role)
		} else if content != nil {
			content = f.string(content, "message content")
		}
		if content != nil {
			items = append(items, document{"type": "message", "role": role, "content": content})
		}
		calls := f.optionalList(msg["tool_calls"], "tool_calls")
		if truthy(msg["function_call"]) {
			function := f.object(msg["function_call"], "function_call")
			id := "call_" + strings.TrimPrefix(newID(responses), "resp_")
			lastFunction[str(function["name"])] = id
			calls = append(calls, document{"id": id, "type": "function", "function": function})
		}
		for _, rawCall := range calls {
			call := f.object(rawCall, "tool call")
			if role != "assistant" || str(call["type"]) != "function" {
				f.invalid("assistant tool calls must be functions")
			}
			function := f.object(call["function"], "tool call function")
			items = append(items, document{"type": "function_call", "call_id": f.string(call["id"], "tool call id"),
				"name": f.string(function["name"], "tool name"), "arguments": f.string(function["arguments"], "tool arguments")})
		}
	}
	return items
}

func (f *requestFields) chatParts(content []any, role string) []document {
	parts := make([]document, 0, len(content))
	for _, raw := range content {
		part := f.object(raw, "content block")
		kind := str(part["type"])
		switch {
		case kind == "text":
			parts = append(parts, textPart(role, f.string(part["text"], "text")))
		case kind == "refusal" && role == "assistant":
			parts = append(parts, document{"type": "refusal", "refusal": f.string(part["refusal"], "refusal")})
		case kind == "image_url" && role == "user":
			image := f.object(part["image_url"], "image_url")
			parts = append(parts, document{"type": "input_image", "image_url": f.string(image["url"], "image URL"),
				"detail": option(image, "detail", "auto")})
		case kind == "file" && role == "user":
			file := document{"type": "input_file"}
			copyFields(file, f.object(part["file"], "file"), "file_id", "file_data", "filename", "file_url")
			parts = append(parts, file)
		default:
			f.invalid("unsupported Chat content block: %q", kind)
		}
	}
	return parts
}

func textPart(role, text string) document {
	kind := "input_text"
	if role == "assistant" {
		kind = "output_text"
	}
	return document{"type": kind, "text": text}
}

func toolOutput(parts []document) any {
	text := make([]string, 0, len(parts))
	for _, part := range parts {
		if str(part["type"]) != "input_text" {
			return parts
		}
		text = append(text, str(part["text"]))
	}
	return strings.Join(text, "\n\n")
}

func (f *requestFields) messagesRequest(body document) document {
	if truthy(body["stop_sequences"]) {
		f.invalid("stop_sequences has no equivalent in the Responses protocol")
	}
	maximum, valid := integer(body["max_tokens"])
	if !valid || maximum <= 0 {
		f.invalid("max_tokens must be a positive integer")
	}
	var input []document
	for _, raw := range f.list(body["messages"], "messages") {
		input = append(input, f.messagesInput(f.object(raw, "message"))...)
	}
	if len(input) == 0 {
		f.invalid("messages must contain at least one input item")
	}

	result := document{"input": input, "max_output_tokens": maximum}
	if system := body["system"]; system != nil {
		if blocks, ok := system.([]any); ok {
			texts := make([]string, 0, len(blocks))
			for _, raw := range blocks {
				part := f.object(raw, "system block")
				if str(part["type"]) != "text" {
					f.invalid("system blocks must contain text")
				}
				texts = append(texts, f.string(part["text"], "system text"))
			}
			system = strings.Join(texts, "\n\n")
		}
		result["instructions"] = f.string(system, "system")
	}
	copyFields(result, body, "temperature", "top_p")
	if truthy(body["metadata"]) {
		metadata := f.object(body["metadata"], "metadata")
		if truthy(metadata["user_id"]) {
			result["safety_identifier"] = f.string(metadata["user_id"], "metadata.user_id")
		}
	}

	var tools []document
	for _, raw := range f.optionalList(body["tools"], "tools") {
		tool := f.object(raw, "tool")
		if tool["type"] != nil && str(tool["type"]) != "custom" {
			f.invalid("only Messages custom function tools are supported")
		}
		spec := document{"type": "function", "name": f.string(tool["name"], "tool name"),
			"parameters": f.object(tool["input_schema"], "tool input_schema"), "strict": option(tool, "strict", false)}
		copyFields(spec, tool, "description")
		tools = append(tools, spec)
	}
	if len(tools) != 0 {
		result["tools"] = tools
	}
	if truthy(body["tool_choice"]) {
		choice := f.object(body["tool_choice"], "tool_choice")
		switch kind := str(choice["type"]); kind {
		case "tool":
			result["tool_choice"] = document{"type": "function", "name": f.string(choice["name"], "tool choice name")}
		case "any":
			result["tool_choice"] = "required"
		case "auto", "none":
			result["tool_choice"] = kind
		default:
			f.invalid("unsupported Messages tool choice")
		}
		if truthy(choice["disable_parallel_tool_use"]) {
			result["parallel_tool_calls"] = false
		}
	}
	var effort any
	if thinking := object(body["thinking"]); str(thinking["type"]) == "enabled" {
		budget, valid := integer(thinking["budget_tokens"])
		if !valid || budget <= 0 {
			f.invalid("thinking.budget_tokens must be a positive integer")
		}
		switch {
		case budget < 4096:
			effort = "low"
		case budget < 16384:
			effort = "medium"
		default:
			effort = "high"
		}
	}
	if output := object(body["output_config"]); output != nil {
		if output["effort"] != nil {
			effort = output["effort"]
			if str(effort) == "max" || str(effort) == "xhigh" {
				effort = "high"
			}
		}
		if format := object(output["format"]); str(format["type"]) == "json_schema" {
			result["text"] = document{"format": document{"type": "json_schema", "name": "response",
				"schema": f.object(format["schema"], "schema"), "strict": true}}
		}
	}
	if effort != nil {
		result["reasoning"] = document{"effort": effort}
	}
	return result
}

func (f *requestFields) messagesInput(msg document) []document {
	role := str(msg["role"])
	if role != "user" && role != "assistant" {
		f.invalid("unsupported Messages role: %q", role)
	}
	if content, ok := msg["content"].(string); ok {
		return []document{{"type": "message", "role": role, "content": content}}
	}

	var items, parts []document
	for _, raw := range f.list(msg["content"], "message content") {
		part := f.object(raw, "content block")
		kind := str(part["type"])
		if role == "assistant" && (kind == "thinking" || kind == "redacted_thinking") {
			continue
		}
		if kind != "tool_use" && kind != "tool_result" {
			parts = append(parts, f.messagesPart(part, role))
			continue
		}
		if len(parts) != 0 {
			items = append(items, document{"type": "message", "role": role, "content": parts})
			parts = nil
		}
		switch {
		case kind == "tool_use" && role == "assistant":
			items = append(items, document{"type": "function_call", "call_id": f.string(part["id"], "tool use id"),
				"name": f.string(part["name"], "tool name"), "arguments": string(encode(f.object(part["input"], "tool input")))})
		case kind == "tool_result" && role == "user":
			items = append(items, document{"type": "function_call_output",
				"call_id": f.string(part["tool_use_id"], "tool use id"), "output": f.messagesToolResult(part)})
		default:
			f.invalid("%s block is invalid in a %s message", kind, role)
		}
	}
	if len(parts) != 0 {
		items = append(items, document{"type": "message", "role": role, "content": parts})
	}
	return items
}

func (f *requestFields) messagesToolResult(part document) any {
	content := option(part, "content", "")
	failed := truthy(part["is_error"])
	if blocks, ok := content.([]any); ok {
		converted := make([]document, 0, len(blocks)+1)
		if failed {
			converted = append(converted, textPart("user", "Tool execution failed"))
		}
		for _, raw := range blocks {
			converted = append(converted, f.messagesPart(f.object(raw, "tool result block"), "user"))
		}
		return toolOutput(converted)
	}
	text := f.string(content, "tool result")
	if failed {
		text = "Tool execution failed: " + text
	}
	return text
}

func (f *requestFields) messagesPart(part document, role string) document {
	kind := str(part["type"])
	if kind == "text" {
		return textPart(role, f.string(part["text"], "text"))
	}
	if role != "user" || (kind != "image" && kind != "document") {
		f.invalid("unsupported Messages content block: %q", kind)
		return nil
	}
	source := f.object(part["source"], kind+" source")
	var uri string
	switch str(source["type"]) {
	case "base64":
		uri = "data:" + f.string(source["media_type"], kind+" media type") + ";base64," + f.string(source["data"], kind+" data")
		if kind == "document" {
			return document{"type": "input_file", "filename": defaultString(str(part["title"]), "document.pdf"), "file_data": uri}
		}
	case "url":
		uri = f.string(source["url"], kind+" URL")
		if kind == "document" {
			return document{"type": "input_file", "file_url": uri}
		}
	case "text":
		if kind == "document" {
			return textPart(role, f.string(source["data"], "document text"))
		}
		f.invalid("image source must be base64 or URL")
	default:
		f.invalid("unsupported %s source", kind)
	}
	return document{"type": "input_image", "image_url": uri, "detail": "auto"}
}
