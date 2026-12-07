package inference

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const requestIDPlaceholder = "$request_id"

type compatibilityFixture struct {
	ActualModel    string `json:"actual_model"`
	Alias          string
	ExtraBody      document   `json:"extra_body"`
	UpstreamReply  document   `json:"upstream_reply"`
	UpstreamEvents []document `json:"upstream_events"`
	Cases          []struct {
		Protocol, Path   string
		Request          document
		ExpectedUpstream document   `json:"expected_upstream"`
		ExpectedReply    document   `json:"expected_reply"`
		ExpectedEvents   []document `json:"expected_events"`
	}
}

func readCompatibilityFixture(t *testing.T) compatibilityFixture {
	t.Helper()
	file, err := os.Open("../../../contracts/fixtures/protocol-matrix.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var fixture compatibilityFixture
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func requestFor(t *testing.T, path string, body document) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encode(body)))
	r.Header.Set("Authorization", "Bearer gateway-key")
	r.Header.Set("Cookie", "secret=value")
	r.Header.Set("Content-Type", "application/json")
	return r
}

func assertEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %s\nwant %s", encode(got), encode(want))
	}
}

func assertStored(t *testing.T, rec Record, wantStatus string, wantUsage *Usage) {
	t.Helper()
	assertEqual(t, rec.Status, wantStatus)
	assertEqual(t, rec.RequestHeaders.Get("Authorization"), "[已隐藏]")
	assertEqual(t, rec.RequestHeaders.Get("Cookie"), "[已隐藏]")
	if !reflect.DeepEqual(rec.Usage, wantUsage) {
		t.Errorf("got usage %+v, want %+v", rec.Usage, wantUsage)
	}
}

func writeEvent(w http.ResponseWriter, event, data string) {
	_, _ = w.Write(encodeSSE(event, data))
	w.(http.Flusher).Flush()
}

func readEvents(t *testing.T, raw io.Reader, id string) []document {
	t.Helper()
	reader := bufio.NewReader(raw)
	result := []document{}
	for {
		frame, err := readSSEFrame(reader)
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		if frame.hasData {
			var data any = frame.data
			if frame.data != "[DONE]" {
				data, err = decodeObject(strings.NewReader(strings.ReplaceAll(frame.data, id, requestIDPlaceholder)))
				if err != nil {
					t.Fatal(err)
				}
			}
			result = append(result, document{"event": frame.event, "data": data})
		}
		if errors.Is(err, io.EOF) {
			return result
		}
	}
}

func TestProtocolCompatibilityMatrix(t *testing.T) {
	fixture := readCompatibilityFixture(t)
	for _, testCase := range fixture.Cases {
		for _, stream := range []bool{false, true} {
			name := testCase.Protocol + "/json"
			if stream {
				name = testCase.Protocol + "/sse"
			}
			t.Run(name, func(t *testing.T) {
				wantUpstream := make(document)
				for key, value := range testCase.ExpectedUpstream {
					wantUpstream[key] = value
				}
				wantUpstream["stream"] = stream
				var modelRequests, generationRequests atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assertEqual(t, r.Header.Get("Authorization"), "Bearer upstream-key")
					switch r.URL.Path {
					case "/v1/models":
						modelRequests.Add(1)
						switch r.URL.Query().Get("after") {
						case "":
							sendJSON(w, 200, []byte("{\"data\":[{\"id\":\"another-model\"}],\"has_more\":true,\"last_id\":\"another-model\"}"))
						case "another-model":
							sendJSON(w, 200, encode(document{"data": []document{{"id": "another-model"}, {"id": fixture.ActualModel}}}))
						default:
							t.Error("unexpected pagination cursor")
							w.WriteHeader(400)
						}
					case "/v1/responses":
						generationRequests.Add(1)
						actual, err := decodeObject(r.Body)
						if err != nil {
							t.Error(err)
						}
						assertEqual(t, actual, wantUpstream)
						if !stream {
							assertEqual(t, r.Header.Get("Accept"), "application/json")
							sendJSON(w, 200, encode(fixture.UpstreamReply))
							return
						}
						assertEqual(t, r.Header.Get("Accept"), "text/event-stream")
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, ": heartbeat\r\n\r\n")
						for index, event := range fixture.UpstreamEvents {
							if index == 2 {
								// Splitting at a JSON property boundary tests multiline data and CRLF.
								pieces := strings.SplitN(string(encode(event)), ",", 2)
								_, _ = io.WriteString(w, "event: "+str(event["type"])+"\r\ndata: "+pieces[0]+",\r\ndata: "+pieces[1]+"\r\n\r\n")
								w.(http.Flusher).Flush()
							} else {
								writeEvent(w, str(event["type"]), string(encode(event)))
							}
						}
					default:
						t.Errorf("unexpected upstream path %s", r.URL.Path)
						w.WriteHeader(404)
					}
				}))
				defer upstream.Close()
				config := Config{BaseURL: upstream.URL + "/v1/", GatewayKey: "gateway-key", UpstreamKey: "upstream-key",
					AllowedModels: []string{fixture.ActualModel}, ModelMap: map[string]string{fixture.Alias: fixture.ActualModel},
					ExtraJSON: fixture.ExtraBody, CaptureBytes: 256 << 10}
				var recorded []Record
				handler := New(func() Config { return config }, func(rec Record) { recorded = append(recorded, rec) })

				body := make(document)
				for key, value := range testCase.Request {
					body[key] = value
				}
				body["stream"] = stream
				r := requestFor(t, testCase.Path, body)
				if testCase.Protocol == messages {
					r.Header.Set("X-API-Key", "gateway-key")
					r.Header.Del("Authorization")
					r.Header.Set("Authorization", "Bearer unrelated")
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				assertEqual(t, w.Code, http.StatusOK)
				if len(recorded) != 1 {
					t.Fatalf("got %d records", len(recorded))
				}
				rec := recorded[0]
				assertStored(t, rec, "completed", &Usage{InputTokens: 1000, OutputTokens: 200, CachedTokens: 400, ReasoningTokens: 17, TotalTokens: 1200})
				assertEqual(t, rec.RequestedModel, fixture.Alias)
				assertEqual(t, rec.Model, fixture.ActualModel)
				assertEqual(t, rec.Stream, stream)
				assertEqual(t, rec.HTTPStatus, http.StatusOK)
				assertEqual(t, modelRequests.Load(), int32(2))
				assertEqual(t, generationRequests.Load(), int32(1))

				header, prefix := "X-Request-Id", "resp_"
				switch testCase.Protocol {
				case chat:
					prefix = "chatcmpl-"
				case messages:
					header, prefix = "Request-Id", "msg_"
				}
				assertEqual(t, w.Header().Get(header), rec.ID)
				if !strings.HasPrefix(rec.ID, prefix) {
					t.Errorf("unexpected ID %s", rec.ID)
				}
				if stream {
					assertEqual(t, w.Header().Get("X-Accel-Buffering"), "no")
					assertEqual(t, rec.SSE, w.Body.String())
					if rec.FirstTokenMS == nil {
						t.Error("missing first token time")
					}
					assertEqual(t, readEvents(t, w.Body, rec.ID), testCase.ExpectedEvents)
					return
				}
				if rec.FirstTokenMS != nil {
					t.Error("unexpected first token time for JSON response")
				}
				actual, err := decodeObject(strings.NewReader(strings.ReplaceAll(w.Body.String(), rec.ID, requestIDPlaceholder)))
				if err != nil {
					t.Fatal(err)
				}
				assertEqual(t, actual, testCase.ExpectedReply)
			})
		}
	}
}

func TestStreamCheckedAgainstBusinessCompletion(t *testing.T) {
	for _, reason := range []string{"incomplete event", "early DONE", "early EOF", "client disconnected"} {
		t.Run(reason, func(t *testing.T) {
			const start = "{\"type\":\"response.created\",\"response\":{\"id\":\"resp_upstream\",\"usage\":{\"input_tokens\":9}}}"
			const delta = "{\"type\":\"response.output_text.delta\",\"delta\":\"Hello\"}"
			const incomplete = "{\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_upstream\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"usage\":{\"input_tokens\":9,\"output_tokens\":2}}}"
			const complete = "{\"type\":\"response.completed\",\"response\":{\"id\":\"resp_upstream\",\"usage\":{\"input_tokens\":9,\"output_tokens\":2}}}"
			allowTermination := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					sendJSON(w, 200, []byte("{\"data\":[{\"id\":\"model\"}]}"))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				writeEvent(w, "response.created", start)
				writeEvent(w, "response.output_text.delta", delta)
				switch reason {
				case "incomplete event":
					writeEvent(w, "response.incomplete", incomplete)
				case "early DONE":
					writeEvent(w, "", "[DONE]")
				case "client disconnected":
					select {
					case <-allowTermination:
						writeEvent(w, "response.completed", complete)
					case <-r.Context().Done():
					}
				}
			}))
			defer upstream.Close()

			config := Config{BaseURL: upstream.URL, GatewayKey: "gateway-key", AllowedModels: []string{"model"},
				CaptureBytes: 512, Timeout: 3 * time.Second}
			records := make(chan Record, 2)
			handler := New(func() Config { return config }, func(rec Record) { records <- rec })
			r := requestFor(t, "/v1/responses", document{"model": "model", "input": "hi", "stream": true})
			w := httptest.NewRecorder()

			wantStatus, wantOutput := "incomplete", int64(2)
			switch reason {
			case "early DONE", "early EOF":
				wantStatus, wantOutput = "failed", 0
				handler.ServeHTTP(w, r)
				if !strings.Contains(w.Body.String(), "response.failed") || strings.Contains(w.Body.String(), "[DONE]") {
					t.Error("expected failure event")
				}
			case "client disconnected":
				wantStatus = "client_disconnected"
				ctx, cancel := context.WithCancel(r.Context())
				defer cancel()
				notified := &notifyWriter{ResponseRecorder: w, wroteDelta: make(chan struct{})}
				go handler.ServeHTTP(notified, r.WithContext(ctx))
				select {
				case <-notified.wroteDelta:
					cancel()
					close(allowTermination)
				case <-time.After(4 * time.Second):
					t.Fatal("first delta did not reach client")
				}
			default:
				handler.ServeHTTP(w, r)
			}

			select {
			case rec := <-records:
				assertStored(t, rec, wantStatus, &Usage{InputTokens: 9, OutputTokens: wantOutput, TotalTokens: 9 + wantOutput})
				assertEqual(t, rec.HTTPStatus, http.StatusOK)
				if !rec.SSETruncated || len(rec.SSE) > config.CaptureBytes/4 {
					t.Error("SSE capture exceeded its share of the limit")
				}
			case <-time.After(4 * time.Second):
				t.Fatal("request was not recorded")
			}
			select {
			case rec := <-records:
				t.Errorf("unexpected second record %s", rec.ID)
			default:
			}
		})
	}
}

type notifyWriter struct {
	*httptest.ResponseRecorder
	wroteDelta chan struct{}
	once       sync.Once
}

func (w *notifyWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	if bytes.Contains(data, []byte("response.output_text.delta")) {
		w.once.Do(func() { close(w.wroteDelta) })
	}
	return n, err
}

func TestModelDiscoveryAndGatewayKeyRotation(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/models" {
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.URL.Query().Get("after") == "" {
			sendJSON(w, 200, []byte("{\"data\":[{\"id\":\"real\",\"owned_by\":\"fixture\"}],\"has_more\":true,\"last_id\":\"real\"}"))
			return
		}
		sendJSON(w, 200, []byte("{\"data\":[{\"id\":\"real\"},{\"id\":\"disabled\"}]}"))
	}))
	defer upstream.Close()
	config := Config{BaseURL: upstream.URL, GatewayKey: "gateway-key", AllowedModels: []string{"real", "unavailable"},
		ModelMap: map[string]string{"alias": "real", "missing": "unavailable"}}
	handler := New(func() Config { return config }, nil)
	for _, version := range []string{"", "2023-06-01"} {
		path := "/models"
		if version != "" {
			path = "/v1/models"
		}
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-API-Key", "gateway-key")
		r.Header.Set("Anthropic-Version", version)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		assertEqual(t, w.Code, http.StatusOK)
		result, err := decodeObject(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		data := list(result["data"])
		if len(data) != 2 {
			t.Fatalf("expected real model and alias, got %v", data)
		}
		assertEqual(t, object(data[0])["id"], "real")
		assertEqual(t, object(data[1])["id"], "alias")
		if version == "" {
			assertEqual(t, result["object"], "list")
			assertEqual(t, object(data[1])["owned_by"], "fixture")
		} else {
			assertEqual(t, result["has_more"], false)
			assertEqual(t, result["first_id"], "real")
			assertEqual(t, result["last_id"], "alias")
			assertEqual(t, object(data[1])["type"], "model")
		}
	}
	config.GatewayKey = "rotated-key"
	r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r.Header.Set("X-API-Key", "gateway-key")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	assertEqual(t, w.Code, http.StatusUnauthorized)
	assertEqual(t, calls.Load(), int32(4))
}

func TestGenerationErrorsUseCallerProtocol(t *testing.T) {
	var generations atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			sendJSON(w, 200, []byte("{\"data\":[{\"id\":\"model\"}]}"))
		case "/responses":
			generations.Add(1)
			sendJSON(w, 429, []byte("{\"error\":{\"message\":\"busy\",\"code\":\"quota\"}}"))
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	config := Config{BaseURL: upstream.URL, GatewayKey: "gateway-key", AllowedModels: []string{"model"}}
	var records []Record
	handler := New(func() Config { return config }, func(rec Record) { records = append(records, rec) })
	for _, tc := range []struct {
		path   string
		body   document
		status int
		kind   string
	}{
		{"/v1/responses", document{"model": "model", "input": "hi"}, 429, "rate_limit_error"},
		{"/chat/completions", document{"model": "model", "messages": []document{{"role": "user", "content": "hi"}}}, 429, "rate_limit_error"},
		{"/v1/messages", document{"model": "model", "max_tokens": 8, "messages": []document{{"role": "user", "content": "hi"}}}, 429, "rate_limit_error"},
		{"/chat/completions", document{"model": "model", "n": 2}, 400, "invalid_request_error"},
		{"/v1/messages", document{"model": "model", "stop_sequences": []string{"end"}}, 400, "invalid_request_error"},
		{"/v1/responses", document{"model": "disabled", "input": "hi"}, 404, "invalid_request_error"},
		{"/v1/messages", document{"model": "disabled", "input": "hi"}, 404, "not_found_error"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, requestFor(t, tc.path, tc.body))
		assertEqual(t, w.Code, tc.status)
		body, err := decodeObject(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		errBody := object(body["error"])
		assertEqual(t, errBody["type"], tc.kind)
		if tc.status == 429 {
			assertEqual(t, errBody["message"], "busy")
			if strings.HasSuffix(tc.path, "/messages") {
				assertEqual(t, body["type"], "error")
			} else {
				assertEqual(t, errBody["code"], "quota")
			}
		}
	}
	assertEqual(t, generations.Load(), int32(3))
	assertEqual(t, len(records), 7)
	for _, rec := range records {
		assertStored(t, rec, "failed", nil)
	}
}
