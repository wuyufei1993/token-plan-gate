package inference

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
)

type document = map[string]any

func decodeObject(r io.Reader) (document, error) {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()
	var value document
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if value == nil {
		return nil, errors.New("expected a JSON object")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("unexpected data after JSON object")
	}
	return value, nil
}

func encode(value any) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
}

func object(value any) document {
	doc, _ := value.(document)
	return doc
}

func list(value any) []any {
	items, _ := value.([]any)
	return items
}

func str(value any) string {
	text, _ := value.(string)
	return text
}

func truthy(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case json.Number:
		number, _ := value.Float64()
		return number != 0
	case []any:
		return len(value) != 0
	case document:
		return len(value) != 0
	default:
		return true
	}
}

func integer(value any) (int64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := number.Int64()
	return i, err == nil
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func option(doc document, name string, fallback any) any {
	if v, exists := doc[name]; exists {
		return v
	}
	return fallback
}

func copyFields(dst, src document, names ...string) {
	for _, name := range names {
		if src[name] != nil {
			dst[name] = src[name]
		}
	}
}

// requestFields retains the first validation error while reading related fields.
type requestFields struct {
	err error
}

func (f *requestFields) invalid(format string, args ...any) {
	if f.err == nil {
		f.err = fmt.Errorf(format, args...)
	}
}

func (f *requestFields) object(v any, field string) document {
	doc, ok := v.(document)
	if !ok {
		f.invalid("%s must be an object", field)
	}
	return doc
}

func (f *requestFields) list(v any, field string) []any {
	items, ok := v.([]any)
	if !ok {
		f.invalid("%s must be an array", field)
	}
	return items
}

func (f *requestFields) optionalList(v any, field string) []any {
	if !truthy(v) {
		return nil
	}
	return f.list(v, field)
}

func (f *requestFields) string(v any, field string) string {
	text, ok := v.(string)
	if !ok {
		f.invalid("%s must be a string", field)
	}
	return text
}

func upstreamPayload(protocol string, body document, model string, stream bool, config Config) (document, error) {
	fields := &requestFields{}
	var converted document
	switch protocol {
	case chat:
		converted = fields.chatRequest(body)
	case messages:
		converted = fields.messagesRequest(body)
	default:
		converted = maps.Clone(body)
	}
	if fields.err != nil {
		return nil, fields.err
	}
	maps.Copy(converted, config.ExtraJSON)
	converted["model"], converted["stream"] = model, stream
	return converted, nil
}
