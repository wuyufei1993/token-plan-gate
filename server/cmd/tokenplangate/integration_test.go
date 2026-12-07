package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/crypto/bcrypt"

	"tokenplangate/server/internal/config"
	"tokenplangate/server/internal/inference"
)

func TestServerGatewayAndLedger(t *testing.T) {
	const (
		password     = "integration-admin-password"
		oldKey       = "sk-integration-initial-gateway-key"
		upstreamKey  = "integration-upstream-key"
		cookieSecret = "integration-request-cookie"
		origin       = "https://admin.example.test"
		model        = "fixture-real"
		alias        = "fixture-alias"
		prompt       = "integration test prompt"
	)
	var upstreamGenerations atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+upstreamKey {
			t.Error("upstream did not receive configured credentials")
			http.Error(w, "unauthorized", 401)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, "{\"data\":[{\"id\":%q}]}", model)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/responses":
			upstreamGenerations.Add(1)
			var request struct {
				Model  string
				Input  string
				Stream bool
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != model || request.Input != prompt || !request.Stream {
				t.Errorf("unexpected upstream request %+v (%v)", request, err)
				http.Error(w, "bad request", 400)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			events := []string{
				`{"type":"response.created","response":{"id":"resp_upstream","status":"in_progress"}}`,
				`{"type":"response.output_text.delta","delta":"Hello"}`,
				`{"type":"response.completed","response":{"id":"resp_upstream","status":"completed","usage":{"input_tokens":1000,"output_tokens":200,"input_tokens_details":{"cached_tokens":400}}}}`,
			}
			for _, event := range events {
				fmt.Fprintf(w, "data: %s\n\n", event)
				w.(http.Flusher).Flush()
			}
		default:
			t.Errorf("unexpected upstream route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	address := integrationAddress(t)
	defaults := config.Defaults()
	defaults.Gateway.APIKey = oldKey
	defaults.Gateway.Listen = address
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	book, settings, err := open(ctx, t.TempDir(), defaults)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { book.DB.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, address, origin, "", hash, book, settings)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not finish shutting down")
		}
	})

	client := &http.Client{Timeout: 5 * time.Second}
	baseURL := "http://" + address.Address()
	waitForIntegrationHTTP(t, client, baseURL+"/healthz", done)
	send := func(method, path, body string, headers http.Header, wantStatus int) integrationResponse {
		t.Helper()
		request, err := http.NewRequest(method, baseURL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header = headers.Clone()
		if request.Header == nil {
			request.Header = make(http.Header)
		}
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		payload, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != wantStatus {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.StatusCode, wantStatus, payload)
		}
		return integrationResponse{header: response.Header, cookies: response.Cookies(), body: payload}
	}
	oldAuth := http.Header{"Authorization": {"Bearer " + oldKey}}
	loginBody := fmt.Sprintf(`{"password":%q}`, password)
	send("GET", "/admin/summary", "", oldAuth, 401)
	send("GET", "/v1/models", "", nil, 401)
	send("POST", "/admin/login", `{"password":"wrong"}`, http.Header{"Origin": {origin}}, 401)
	send("POST", "/admin/login", loginBody, http.Header{"Origin": {"https://other.example.test"}}, 403)
	login := send("POST", "/admin/login", loginBody, http.Header{"Origin": {origin}}, 200)
	if len(login.cookies) != 1 || !login.cookies[0].Secure || !login.cookies[0].HttpOnly || login.cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("unexpected management cookie attributes: %v", login.header.Values("Set-Cookie"))
	}
	var session struct {
		Authenticated bool
		CSRF          string
	}
	login.decode(t, &session)
	if !session.Authenticated || session.CSRF == "" {
		t.Fatal("login did not return a CSRF token")
	}
	// The production listener speaks HTTP behind TLS termination. Forward the secure
	// cookie explicitly here, then verify the same session works for management only.
	sessionHeader := http.Header{"Cookie": {login.cookies[0].Name + "=" + login.cookies[0].Value}}
	writeHeader := sessionHeader.Clone()
	writeHeader.Set("Origin", origin)
	writeHeader.Set("X-CSRF-Token", session.CSRF)
	send("GET", "/v1/models", "", sessionHeader, 401)

	const gatewayPath = "/admin/settings/gateway"
	var gateway struct{ Revision int64 }
	send("GET", gatewayPath, "", sessionHeader, 200).decode(t, &gateway)
	gatewayChange := fmt.Sprintf(`{"revision":%d,"value":{"upstream":{"base_url":%q,"api_key":%q,"timeout_seconds":5},"rotate_key":true}}`,
		gateway.Revision, upstream.URL+"/v1", upstreamKey)
	missingCSRF := writeHeader.Clone()
	missingCSRF.Del("X-CSRF-Token")
	send("PUT", gatewayPath, gatewayChange, missingCSRF, 403)
	wrongOrigin := writeHeader.Clone()
	wrongOrigin.Set("Origin", "https://other.example.test")
	send("PUT", gatewayPath, gatewayChange, wrongOrigin, 403)
	saved := send("PUT", gatewayPath, gatewayChange, writeHeader, 200)
	saved.exclude(t, oldKey, upstreamKey)
	send("PUT", gatewayPath, gatewayChange, writeHeader, 409)
	send("GET", "/v1/models", "", oldAuth, 401)

	var keyResponse struct{ Key string }
	send("GET", "/admin/gateway-key", "", sessionHeader, 200).decode(t, &keyResponse)
	if !strings.HasPrefix(keyResponse.Key, "sk-") || keyResponse.Key == oldKey {
		t.Fatal("gateway key did not rotate")
	}
	newAuth := http.Header{"Authorization": {"Bearer " + keyResponse.Key}}
	saved.exclude(t, keyResponse.Key)
	send("GET", "/admin/gateway-key", "", newAuth, 401)

	type modelList struct {
		Data []struct{ ID string }
	}
	var discovered, enabled modelList
	send("GET", "/admin/models", "", sessionHeader, 200).decode(t, &discovered)
	if len(discovered.Data) != 1 || discovered.Data[0].ID != model {
		t.Fatalf("unexpected upstream models: %+v", discovered.Data)
	}
	send("GET", "/v1/models", "", newAuth, 200).decode(t, &enabled)
	if len(enabled.Data) != 0 {
		t.Fatalf("expected empty allowlist before enabling a model: %+v", enabled.Data)
	}

	const pricing = `{"currency":"CNY","per":1000000,"default":{"input":0,"cache_read":0,"output":0},"models":{"fixture-real":{"input":10,"cache_read":2,"output":20}}}`
	const modelPath, pricingPath = "/admin/settings/models", "/admin/settings/pricing"
	var modelSettings, pricingSettings struct{ Revision int64 }
	send("GET", modelPath, "", sessionHeader, 200).decode(t, &modelSettings)
	send("GET", pricingPath, "", sessionHeader, 200).decode(t, &pricingSettings)
	modelChange := fmt.Sprintf(`{"revision":%d,"value":{"allowlist":[%q],"model_map":{%q:%q},"pricing":%s}}`,
		modelSettings.Revision, model, alias, model, pricing)
	send("PUT", modelPath, modelChange, writeHeader, 200)
	stalePricing := fmt.Sprintf(`{"revision":%d,"value":%s}`, pricingSettings.Revision, pricing)
	send("PUT", pricingPath, stalePricing, writeHeader, 409)

	send("GET", "/v1/models", "", newAuth, 200).decode(t, &enabled)
	if len(enabled.Data) != 2 || enabled.Data[0].ID != model || enabled.Data[1].ID != alias {
		t.Fatalf("unexpected client models: %+v", enabled.Data)
	}
	var legacyModels modelList
	send("GET", "/models", "", newAuth, 200).decode(t, &legacyModels)
	if len(legacyModels.Data) != 2 || legacyModels.Data[0].ID != model || legacyModels.Data[1].ID != alias {
		t.Fatalf("unexpected models on the unversioned route: %+v", legacyModels.Data)
	}

	generationHeaders := newAuth.Clone()
	generationHeaders.Set("X-Api-Key", keyResponse.Key)
	generationHeaders.Set("Cookie", "client="+cookieSecret)
	generation := send("POST", "/v1/responses", fmt.Sprintf(`{"model":%q,"input":%q,"stream":true}`, alias, prompt), generationHeaders, 200)
	requestID := generation.header.Get("X-Request-Id")
	if requestID == "" || !strings.Contains(string(generation.body), "response.completed") || upstreamGenerations.Load() != 1 {
		t.Fatalf("expected one completed stream with a request ID, got %q after %d upstream calls", generation.body, upstreamGenerations.Load())
	}

	var summary struct {
		ConsumedYuan decimal.Decimal `json:"consumed_yuan"`
		RequestCount int             `json:"request_count"`
		ByModel      []struct {
			Model string
			Yuan  decimal.Decimal
		} `json:"by_model"`
	}
	send("GET", "/admin/summary", "", sessionHeader, 200).decode(t, &summary)
	wantYuan := decimal.RequireFromString("0.0108")
	if summary.RequestCount != 1 || !summary.ConsumedYuan.Equal(wantYuan) || len(summary.ByModel) != 1 ||
		summary.ByModel[0].Model != model || !summary.ByModel[0].Yuan.Equal(wantYuan) {
		t.Fatalf("expected one billed request for %s at ¥%s, got %+v", model, wantYuan, summary)
	}

	type requestSummary struct {
		RequestID      string `json:"request_id"`
		RequestedModel string `json:"requested_model"`
		Model          string
		Status         string
		Stream         bool
		HTTPStatus     int    `json:"http_status"`
		InputTokens    int    `json:"input_tokens"`
		OutputTokens   int    `json:"output_tokens"`
		CachedTokens   int    `json:"cached_tokens"`
		FirstTokenMS   *int64 `json:"first_token_ms"`
		Yuan           decimal.Decimal
		DetailState    string `json:"detail_state"`
	}
	checkRow := func(row requestSummary) {
		t.Helper()
		if row.RequestID != requestID || row.Model != model || row.RequestedModel != alias || row.Status != "completed" ||
			!row.Stream || row.HTTPStatus != 200 || row.InputTokens != 1000 || row.OutputTokens != 200 ||
			row.CachedTokens != 400 || row.FirstTokenMS == nil || !row.Yuan.Equal(wantYuan) || row.DetailState != "captured" {
			t.Errorf("unexpected request summary: %+v", row)
		}
	}
	var requests struct {
		Items []requestSummary
	}
	list := send("GET", "/admin/requests?outcome=success&type=stream", "", sessionHeader, 200)
	list.exclude(t, oldKey, upstreamKey, keyResponse.Key, cookieSecret, prompt)
	list.decode(t, &requests)
	if len(requests.Items) != 1 {
		t.Fatalf("expected one successful stream in the ledger, got %d", len(requests.Items))
	}
	checkRow(requests.Items[0])

	var detail struct {
		requestSummary
		Request struct {
			Path    string
			Headers [][2]string
			Body    string
		}
		Response struct {
			SSE        string
			HTTPStatus int `json:"http_status"`
		}
	}
	stored := send("GET", "/admin/requests/"+requestID, "", sessionHeader, 200)
	stored.exclude(t, oldKey, upstreamKey, keyResponse.Key, cookieSecret)
	stored.decode(t, &detail)
	checkRow(detail.requestSummary)
	if detail.Request.Path != "/v1/responses" || !strings.Contains(detail.Request.Body, prompt) ||
		detail.Response.HTTPStatus != 200 || !strings.Contains(detail.Response.SSE, "response.completed") {
		t.Fatalf("request and response details did not match the completed stream")
	}
	redacted := make(map[string]bool)
	for _, header := range detail.Request.Headers {
		if header[1] == "[REDACTED]" || header[1] == "[已隐藏]" {
			redacted[strings.ToLower(header[0])] = true
		}
	}
	for _, name := range []string{"authorization", "x-api-key", "cookie"} {
		if !redacted[name] {
			t.Errorf("sensitive header %s is missing its redaction marker", name)
		}
	}

	send("GET", gatewayPath, "", sessionHeader, 200).decode(t, &gateway)
	next := integrationAddress(t)
	listenChange := fmt.Sprintf(`{"revision":%d,"value":{"listen":{"host":%q,"port":%d}}}`, gateway.Revision, next.Host, next.Port)
	send("PUT", gatewayPath, listenChange, writeHeader, 400)
	send("GET", "/v1/models", "", newAuth, 200)

	const budgetPath = "/admin/settings/budget"
	var budget struct{ Revision int64 }
	send("GET", budgetPath, "", sessionHeader, 200).decode(t, &budget)
	budgetChange := fmt.Sprintf(`{"revision":%d,"value":{"monthly_yuan":100,"reset_day":1,"reset_time":"00:00","remaining_yuan":0}}`, budget.Revision)
	send("PUT", budgetPath, budgetChange, writeHeader, 200)
	var adjusted struct {
		Remaining decimal.Decimal `json:"remaining_yuan"`
		Consumed  decimal.Decimal `json:"consumed_yuan"`
	}
	send("GET", "/admin/summary", "", sessionHeader, 200).decode(t, &adjusted)
	if !adjusted.Remaining.IsZero() || !adjusted.Consumed.IsPositive() {
		t.Fatalf("expected zero remaining and positive historic consumption, got %+v", adjusted)
	}
	state := settings.Snapshot()
	if err := book.Record(t.Context(), inference.Record{
		ID: "after-budget-adjustment", EndedAt: time.Now(), Model: model, Status: "completed",
		Usage: &inference.Usage{InputTokens: 1000},
	}, state.Price, 0); err != nil {
		t.Fatal(err)
	}
	send("GET", "/admin/summary", "", sessionHeader, 200).decode(t, &adjusted)
	if !adjusted.Remaining.Equal(decimal.RequireFromString("-0.01")) {
		t.Fatalf("expected only new usage to deduct from balance, got %+v", adjusted)
	}
	_, nextCycle := state.Budget.Cycle(time.Now())
	reset, err := book.Summary(t.Context(), state.Budget, nextCycle)
	if err != nil || !state.Budget.Monthly.Equal(reset["remaining_yuan"].(decimal.Decimal)) {
		t.Fatalf("next cycle did not reset to the monthly budget: %v (%v)", reset, err)
	}
}

type integrationResponse struct {
	header  http.Header
	cookies []*http.Cookie
	body    []byte
}

func (r integrationResponse) decode(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.body, dst); err != nil {
		t.Fatalf("decode response %q: %v", r.body, err)
	}
}

func (r integrationResponse) exclude(t *testing.T, values ...string) {
	t.Helper()
	for _, value := range values {
		if value != "" && strings.Contains(string(r.body), value) {
			t.Error("response exposed a credential or request body")
		}
	}
}

func integrationAddress(t *testing.T) config.Listen {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return config.Listen{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}
}

func waitForIntegrationHTTP(t *testing.T, client *http.Client, endpoint string, done chan error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("server stopped before %s was ready: %v", endpoint, err)
		default:
		}
		response, err := client.Get(endpoint)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == 200 {
				return
			}
			t.Fatalf("readiness probe %s returned %d", endpoint, response.StatusCode)
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %s: %v", endpoint, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
