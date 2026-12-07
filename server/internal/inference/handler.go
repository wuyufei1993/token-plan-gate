package inference

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const maxRequestBody = 64 << 20

type Config struct {
	BaseURL, UpstreamKey, GatewayKey string
	Timeout                          time.Duration
	ExtraJSON                        map[string]any
	AllowedModels                    []string
	ModelMap                         map[string]string
	CaptureBytes                     int
}

type Usage struct {
	InputTokens, OutputTokens, CachedTokens, ReasoningTokens, TotalTokens int64
}

type Record struct {
	ID, Protocol, RequestedModel, Model, Status, ClientIP, Error string
	Method, Path, RequestProto, ResponseProto                    string
	StartedAt, EndedAt                                           time.Time
	Stream                                                       bool
	HTTPStatus                                                   int
	DurationMS                                                   int64
	FirstTokenMS                                                 *int64
	Usage                                                        *Usage
	RequestHeaders, ResponseHeaders                              http.Header
	RequestBody, ResponseBody, SSE                               string
	RequestTruncated, ResponseTruncated, SSETruncated            bool
}

type Handler struct {
	snapshot func() Config
	record   func(Record)
	client   *http.Client
	catalog  modelCatalog
}

func New(snapshot func() Config, record func(Record)) *Handler {
	return &Handler{
		snapshot: snapshot,
		record:   record,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
}

const (
	responses = "responses"
	chat      = "chat"
	messages  = "messages"
)

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if r.Method == http.MethodGet && path == "/healthz" {
		sendJSON(w, http.StatusOK, []byte("{\"ok\":true}"))
		return
	}
	path = strings.TrimPrefix(path, "/v1")
	if r.Method == http.MethodGet && path == "/models" {
		h.serveModels(w, r, h.snapshot())
		return
	}
	if r.Method == http.MethodPost {
		switch path {
		case "/responses":
			h.generate(w, r, responses)
			return
		case "/chat/completions":
			h.generate(w, r, chat)
			return
		case "/messages":
			h.generate(w, r, messages)
			return
		}
	}
	sendJSON(w, http.StatusNotFound, encode(protocolError(responses, 404, "not found", nil)))
}

func authorized(r *http.Request, key string) bool {
	if key == "" {
		return false
	}
	auth := r.Header.Get("Authorization")
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "bearer ") &&
		subtle.ConstantTimeCompare([]byte(strings.TrimSpace(auth[7:])), []byte(key)) == 1 {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(key)) == 1
}

func redactHeaders(headers http.Header) http.Header {
	headers = headers.Clone()
	for name, values := range headers {
		for _, part := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
			return r == '-' || r == '_'
		}) {
			switch part {
			case "authorization", "cookie", "cookie2", "token", "secret", "password", "credential", "key", "apikey":
				for i := range values {
					values[i] = "[已隐藏]"
				}
			}
		}
	}
	return headers
}

func newID(protocol string) string {
	var random [16]byte
	_, _ = rand.Read(random[:])
	prefix := "resp_"
	switch protocol {
	case chat:
		prefix = "chatcmpl-"
	case messages:
		prefix = "msg_"
	}
	return prefix + hex.EncodeToString(random[:])
}

func sendJSON(w http.ResponseWriter, status int, data []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

type capture struct {
	data      []byte
	limit     int
	truncated bool
}

func (c *capture) add(data []byte) {
	if c.limit <= 0 {
		return
	}
	remaining := c.limit - len(c.data)
	if len(data) > remaining {
		data = data[:remaining]
		c.truncated = true
	}
	c.data = append(c.data, data...)
}

func (c *capture) text() string {
	return strings.ToValidUTF8(string(c.data), "\uFFFD")
}

func (h *Handler) generate(w http.ResponseWriter, r *http.Request, protocol string) {
	config := h.snapshot()
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	rec := Record{
		ID: newID(protocol), Protocol: protocol, ClientIP: ip,
		Method: r.Method, Path: r.URL.Path, RequestProto: r.Proto,
		ResponseProto: r.Proto, StartedAt: time.Now(),
		RequestHeaders: redactHeaders(r.Header), Status: "failed",
	}
	requestCapture := capture{limit: config.CaptureBytes / 2}
	responseCapture := capture{limit: config.CaptureBytes / 2}
	if protocol == messages {
		w.Header().Set("Request-Id", rec.ID)
	} else {
		w.Header().Set("X-Request-Id", rec.ID)
	}
	defer func() {
		if h.record == nil {
			return
		}
		rec.EndedAt = time.Now()
		rec.DurationMS = rec.EndedAt.Sub(rec.StartedAt).Round(time.Millisecond).Milliseconds()
		characters := 0
		for index := range rec.Error {
			if characters == 500 {
				rec.Error = rec.Error[:index]
				break
			}
			characters++
		}
		rec.ResponseHeaders = redactHeaders(w.Header())
		rec.RequestBody, rec.RequestTruncated = requestCapture.text(), requestCapture.truncated
		rec.ResponseBody, rec.ResponseTruncated = responseCapture.text(), responseCapture.truncated
		h.record(rec)
	}()
	writeResponse := func(status int, data []byte) {
		rec.HTTPStatus = status
		responseCapture.add(data)
		sendJSON(w, status, data)
	}
	fail := func(status int, message string, code any) {
		rec.Error = message
		writeResponse(status, encode(protocolError(protocol, status, message, code)))
	}

	if !authorized(r, config.GatewayKey) {
		fail(401, "invalid gateway api key", nil)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	requestCapture.add(raw)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(413, "request body too large", nil)
		} else {
			fail(400, "bad request body: "+err.Error(), nil)
		}
		return
	}
	if !utf8.Valid(raw) {
		fail(400, "request body must be UTF-8", nil)
		return
	}
	body, err := decodeObject(bytes.NewReader(raw))
	if err != nil {
		fail(400, "bad request body: "+err.Error(), nil)
		return
	}
	if stream, exists := body["stream"]; exists {
		var valid bool
		rec.Stream, valid = stream.(bool)
		if !valid {
			fail(400, "stream must be a boolean", nil)
			return
		}
	}
	rec.RequestedModel = str(body["model"])
	if rec.RequestedModel == "" {
		fail(400, "model is required", nil)
		return
	}
	rec.Model = rec.RequestedModel
	if alias, exists := config.ModelMap[rec.Model]; exists {
		rec.Model = alias
	}
	if !slices.Contains(config.AllowedModels, rec.Model) {
		rec.Model = rec.RequestedModel
		fail(404, "model is not allowed: "+rec.RequestedModel, "model_not_found")
		return
	}
	payload, err := upstreamPayload(protocol, body, rec.Model, rec.Stream, config)
	if err != nil {
		fail(400, "bad request body: "+err.Error(), nil)
		return
	}
	catalog, err := h.loadModels(r.Context(), config, false)
	if err != nil {
		fail(502, "unable to verify upstream model availability", nil)
		return
	}
	if !slices.ContainsFunc(catalog, func(item map[string]any) bool { return item["id"] == rec.Model }) {
		fail(404, "model is unavailable upstream: "+rec.RequestedModel, "model_not_found")
		return
	}

	ctx := r.Context()
	if rec.Stream {
		// The upstream stream may still report billable usage after the client leaves.
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout(config))
	defer cancel()
	upstream, err := h.open(ctx, config, "/responses", payload, rec.Stream)
	if err != nil {
		fail(502, "upstream unreachable: "+err.Error(), nil)
		return
	}
	defer upstream.Body.Close()
	if upstream.StatusCode < 200 || upstream.StatusCode >= 300 {
		message, code := upstreamError(upstream)
		fail(mappedHTTPStatus(upstream.StatusCode), message, code)
		return
	}
	if rec.Stream {
		if !isEventStream(upstream.Header.Get("Content-Type")) {
			fail(502, "upstream did not return an event stream", nil)
			return
		}
		// The response summary and SSE events share the response half of the capture limit.
		responseCapture.limit -= config.CaptureBytes / 4
		if deadline, ok := ctx.Deadline(); ok {
			controller := http.NewResponseController(w)
			if controller.SetWriteDeadline(deadline.Add(time.Second)) == nil {
				defer controller.SetWriteDeadline(time.Time{})
			}
		}
		h.stream(w, r, upstream.Body, body, &rec, &responseCapture, config.CaptureBytes/4)
		return
	}

	data, err := io.ReadAll(upstream.Body)
	if err != nil {
		fail(502, "upstream read failed: "+err.Error(), nil)
		return
	}
	document, err := decodeObject(bytes.NewReader(data))
	if err != nil {
		fail(502, "invalid upstream response", nil)
		return
	}
	rec.Status = str(document["status"])
	if rec.Status == "" {
		rec.Status = "completed"
		if truthy(document["error"]) {
			rec.Status = "failed"
		}
	}
	rec.Usage = ledgerUsage(document["usage"])
	upstreamError := object(document["error"])
	rec.Error = str(upstreamError["message"])
	if rec.Error == "" {
		rec.Error = str(document["error"])
	}
	if (rec.Status == "failed" || rec.Status == "cancelled") && (protocol != responses || !truthy(document["id"])) {
		fail(502, defaultString(rec.Error, "upstream generation did not complete"), upstreamError["code"])
		return
	}
	if protocol == responses {
		writeResponse(upstream.StatusCode, data)
		return
	}
	result, err := outwardResponse(protocol, document, rec.ID, rec.RequestedModel, body)
	if err != nil {
		rec.Status = "failed"
		fail(502, "invalid upstream response: "+err.Error(), nil)
		return
	}
	writeResponse(upstream.StatusCode, encode(result))
}

func upstreamTimeout(config Config) time.Duration {
	if config.Timeout <= 0 {
		return 300 * time.Second
	}
	return config.Timeout
}

func (h *Handler) open(ctx context.Context, config Config, path string, payload map[string]any, stream bool) (*http.Response, error) {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		method = http.MethodPost
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(config.BaseURL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+config.UpstreamKey)
	req.Header.Set("Accept", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil
	}
	return h.client.Do(req)
}

func mappedHTTPStatus(status int) int {
	switch status {
	case 400, 401, 403, 404, 413, 422, 429, 503, 529:
		return status
	default:
		return 502
	}
}

func upstreamError(upstream *http.Response) (string, any) {
	message, code := fmt.Sprintf("upstream HTTP %d", upstream.StatusCode), any(upstream.StatusCode)
	document, err := decodeObject(io.LimitReader(upstream.Body, 64<<10))
	if err != nil {
		return message, code
	}
	errorObject := object(document["error"])
	if errorObject == nil {
		errorObject = document
	}
	if value := errorObject["code"]; truthy(value) {
		code = value
	}
	return defaultString(str(errorObject["message"]), message), code
}
