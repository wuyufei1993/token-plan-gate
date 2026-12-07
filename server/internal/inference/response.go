package inference

import (
	"errors"
	"maps"
	"strings"
	"time"
)

func ledgerUsage(value any) *Usage {
	usage := object(value)
	if len(usage) == 0 {
		return nil
	}
	in := object(option(usage, "input_tokens_details", usage["prompt_tokens_details"]))
	out := object(option(usage, "output_tokens_details", usage["completion_tokens_details"]))
	count := func(value any) int64 {
		n, _ := integer(value)
		return max(0, n)
	}
	result := &Usage{
		InputTokens:     count(option(usage, "input_tokens", usage["prompt_tokens"])),
		OutputTokens:    count(option(usage, "output_tokens", usage["completion_tokens"])),
		CachedTokens:    count(in["cached_tokens"]),
		ReasoningTokens: count(out["reasoning_tokens"]),
		TotalTokens:     count(usage["total_tokens"]),
	}
	if result.TotalTokens == 0 {
		result.TotalTokens = result.InputTokens + result.OutputTokens
	}
	return result
}

func chatUsage(value any) any {
	usage := ledgerUsage(value)
	if usage == nil {
		return nil
	}
	doc := object(value)
	in := document{}
	maps.Copy(in, object(option(doc, "input_tokens_details", doc["prompt_tokens_details"])))
	in["cached_tokens"] = usage.CachedTokens
	out := document{}
	maps.Copy(out, object(option(doc, "output_tokens_details", doc["completion_tokens_details"])))
	out["reasoning_tokens"] = usage.ReasoningTokens
	return document{"prompt_tokens": usage.InputTokens, "completion_tokens": usage.OutputTokens,
		"total_tokens": usage.TotalTokens, "prompt_tokens_details": in, "completion_tokens_details": out}
}

func messagesUsage(value any) document {
	usage := ledgerUsage(value)
	if usage == nil {
		usage = &Usage{}
	}
	cached := min(usage.CachedTokens, usage.InputTokens)
	return document{"input_tokens": usage.InputTokens - cached, "output_tokens": usage.OutputTokens,
		"cache_creation_input_tokens": 0, "cache_read_input_tokens": cached}
}

func terminalReason(response document, protocol string, legacy, sawTools, sawRefusal bool) string {
	if str(response["status"]) == "incomplete" {
		switch str(object(response["incomplete_details"])["reason"]) {
		case "max_output_tokens":
			if protocol == chat {
				return "length"
			}
			return "max_tokens"
		case "content_filter":
			if protocol == chat {
				return "content_filter"
			}
			return "refusal"
		}
	}
	for _, raw := range list(response["output"]) {
		item := object(raw)
		if str(item["type"]) == "function_call" {
			sawTools = true
		}
		if protocol == messages {
			for _, rawPart := range list(item["content"]) {
				if str(object(rawPart)["type"]) == "refusal" {
					sawRefusal = true
				}
			}
		}
	}
	if sawTools {
		if protocol == messages {
			return "tool_use"
		}
		if legacy {
			return "function_call"
		}
		return "tool_calls"
	}
	if protocol == chat {
		return "stop"
	}
	if sawRefusal {
		return "refusal"
	}
	return "end_turn"
}

func callID(item document) any {
	if truthy(item["call_id"]) {
		return item["call_id"]
	}
	return item["id"]
}

func functionCall(item document) document {
	return document{"name": str(item["name"]), "arguments": str(item["arguments"])}
}

func useLegacyFunctions(request document) bool {
	return truthy(request["functions"]) && !truthy(request["tools"])
}

func outwardResponse(protocol string, response document, id, model string, request document) (document, error) {
	switch protocol {
	case chat:
		return chatResponse(response, id, model, request), nil
	case messages:
		return messagesResponse(response, id, model)
	default:
		return response, nil
	}
}

func chatResponse(response document, id, model string, request document) document {
	var text, refusal, reasoning strings.Builder
	var tools []document
	var logprobs []any
	for _, raw := range list(response["output"]) {
		item := object(raw)
		switch str(item["type"]) {
		case "function_call":
			tools = append(tools, document{"id": callID(item), "type": "function", "function": functionCall(item)})
		case "message":
			for _, block := range list(item["content"]) {
				part := object(block)
				switch str(part["type"]) {
				case "output_text":
					text.WriteString(str(part["text"]))
					logprobs = append(logprobs, list(part["logprobs"])...)
				case "refusal":
					refusal.WriteString(str(part["refusal"]))
				}
			}
		case "reasoning":
			for _, block := range list(item["summary"]) {
				part := object(block)
				if str(part["type"]) == "summary_text" {
					reasoning.WriteString(str(part["text"]))
				}
			}
		}
	}

	legacy := useLegacyFunctions(request)
	message := document{"role": "assistant", "content": nil, "refusal": nil}
	if text.Len() != 0 {
		message["content"] = text.String()
	}
	if refusal.Len() != 0 {
		message["refusal"] = refusal.String()
	}
	if reasoning.Len() != 0 {
		message["reasoning_content"] = reasoning.String()
	}
	if len(tools) != 0 {
		if legacy {
			message["function_call"] = tools[0]["function"]
		} else {
			message["tool_calls"] = tools
		}
	}
	created, _ := integer(response["created_at"])
	if created == 0 {
		created = time.Now().Unix()
	}
	choice := document{"index": 0, "message": message, "finish_reason": terminalReason(response, chat, legacy, false, false),
		"logprobs": chatLogprobs(logprobs)}
	result := document{"id": id, "object": "chat.completion", "model": model, "created": created, "choices": []document{choice}}
	if usage := chatUsage(response["usage"]); usage != nil {
		result["usage"] = usage
	}
	copyFields(result, response, "service_tier", "system_fingerprint")
	return result
}

func chatLogprobs(values []any) any {
	if len(values) == 0 {
		return nil
	}
	return document{"content": values, "refusal": nil}
}

func messagesResponse(response document, id, model string) (document, error) {
	content := []document{}
	for _, raw := range list(response["output"]) {
		item := object(raw)
		switch str(item["type"]) {
		case "message":
			for _, block := range list(item["content"]) {
				part := object(block)
				kind := str(part["type"])
				if kind == "output_text" || kind == "refusal" {
					content = append(content, document{"type": "text", "text": str(option(part, "text", part["refusal"]))})
				}
			}
		case "function_call":
			args := defaultString(str(item["arguments"]), "{}")
			input, err := decodeObject(strings.NewReader(args))
			if err != nil {
				return nil, errors.New("upstream returned invalid function arguments")
			}
			content = append(content, document{"type": "tool_use", "id": callID(item), "name": item["name"], "input": input})
		}
	}
	return document{"id": id, "type": "message", "role": "assistant", "model": model, "content": content,
		"stop_reason": terminalReason(response, messages, false, false, false), "stop_sequence": nil,
		"usage": messagesUsage(response["usage"])}, nil
}

func protocolError(protocol string, status int, message string, code any) document {
	if protocol == messages {
		kind := "api_error"
		switch status {
		case 400, 422:
			kind = "invalid_request_error"
		case 401:
			kind = "authentication_error"
		case 403:
			kind = "permission_error"
		case 404:
			kind = "not_found_error"
		case 413:
			kind = "request_too_large"
		case 429:
			kind = "rate_limit_error"
		case 529:
			kind = "overloaded_error"
		}
		return document{"type": "error", "error": document{"type": kind, "message": message}}
	}
	kind := "upstream_error"
	switch status {
	case 400, 404, 413, 422:
		kind = "invalid_request_error"
	case 401:
		kind = "authentication_error"
	case 403:
		kind = "permission_error"
	case 429:
		kind = "rate_limit_error"
	}
	return document{"error": document{"type": kind, "message": message, "code": code}}
}
