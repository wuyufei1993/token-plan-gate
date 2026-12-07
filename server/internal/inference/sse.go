package inference

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

var errSSETooLarge = errors.New("upstream event exceeds 64 MiB")

func isEventStream(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "text/event-stream"
}

type sseFrame struct {
	raw         []byte
	event, data string
	hasData     bool
}

func readSSEFrame(reader *bufio.Reader) (sseFrame, error) {
	var frame sseFrame
	var data []string
	for {
		var line []byte
		for {
			fragment, err := reader.ReadSlice('\n')
			if len(frame.raw)+len(line)+len(fragment) > maxRequestBody {
				return sseFrame{}, errSSETooLarge
			}
			line = append(line, fragment...)
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return sseFrame{}, err
			}
			if len(line) == 0 {
				frame.data = strings.Join(data, "\n")
				return frame, err
			}
			break
		}
		frame.raw = append(frame.raw, line...)
		text := strings.TrimRight(string(line), "\r\n")
		if text == "" {
			frame.data = strings.Join(data, "\n")
			return frame, nil
		}
		field, value, _ := strings.Cut(text, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			frame.event = value
		case "data":
			data = append(data, value)
			frame.hasData = true
		}
	}
}

func encodeSSE(event string, data any) []byte {
	var frame bytes.Buffer
	if event != "" {
		frame.WriteString("event: " + event + "\n")
	}
	frame.WriteString("data: ")
	if text, ok := data.(string); ok {
		frame.WriteString(text)
	} else {
		frame.Write(encode(data))
	}
	frame.WriteString("\n\n")
	return frame.Bytes()
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request, upstream io.Reader, request document, rec *Record, responseCapture *capture, limit int) {
	rec.HTTPStatus = 200
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	responder := http.NewResponseController(w)
	captured := capture{limit: limit}
	clientGone := false
	flush := func() {
		if err := responder.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			clientGone = true
		}
	}
	flush()
	emit := func(frame []byte) {
		captured.add(frame)
		clientGone = clientGone || r.Context().Err() != nil
		if clientGone {
			return
		}
		if _, err := w.Write(frame); err != nil {
			clientGone = true
			return
		}
		flush()
	}
	adapter := newStreamAdapter(rec.Protocol, rec.ID, rec.RequestedModel, request, emit)
	reader := bufio.NewReader(upstream)
	terminal := false
	for {
		frame, err := readSSEFrame(reader)
		if rec.Protocol == responses && len(frame.raw) != 0 && frame.data != "[DONE]" {
			emit(frame.raw)
		}
		if frame.hasData {
			if frame.data == "[DONE]" {
				break
			}
			event, decodeErr := decodeObject(strings.NewReader(frame.data))
			if decodeErr == nil {
				kind := defaultString(str(event["type"]), frame.event)
				if rec.FirstTokenMS == nil && strings.HasSuffix(kind, ".delta") {
					delay := time.Since(rec.StartedAt).Round(time.Millisecond).Milliseconds()
					rec.FirstTokenMS = &delay
				}
				terminal, decodeErr = adapter.feed(kind, event)
				if decodeErr != nil {
					rec.Error = "invalid upstream stream: " + decodeErr.Error()
					break
				}
				if terminal {
					break
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				rec.Error = "upstream stream interrupted: " + err.Error()
			}
			break
		}
	}
	if !terminal {
		rec.Error = defaultString(rec.Error, "upstream stream ended before completion")
		adapter.fail(rec.Error, nil)
	}

	rec.Status = defaultString(str(adapter.response["status"]), "failed")
	upstreamError := object(adapter.response["error"])
	rec.Error = defaultString(rec.Error, str(upstreamError["message"]))
	rec.Usage = ledgerUsage(adapter.response["usage"])
	if clientGone || r.Context().Err() != nil {
		rec.Status = "client_disconnected"
	}
	summary := adapter.response
	if rec.Protocol != responses {
		switch str(adapter.response["status"]) {
		case "failed", "cancelled":
			summary = protocolError(rec.Protocol, 502, defaultString(rec.Error, "upstream generation did not complete"), upstreamError["code"])
		default:
			outward, err := outwardResponse(rec.Protocol, adapter.response, rec.ID, rec.RequestedModel, request)
			if err == nil {
				summary = outward
			}
		}
	}
	if responseCapture.limit > 0 {
		responseCapture.add(encode(summary))
	}
	rec.SSE, rec.SSETruncated = captured.text(), captured.truncated
}
