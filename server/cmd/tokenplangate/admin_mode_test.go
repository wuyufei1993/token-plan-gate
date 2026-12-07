package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"golang.org/x/crypto/bcrypt"

	"tokenplangate/server/internal/admin"
	"tokenplangate/server/internal/config"
)

func newAdminServer(t *testing.T, hash []byte) *httptest.Server {
	t.Helper()
	book, settings, err := open(t.Context(), t.TempDir(), config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { book.DB.Close() })
	handler := &admin.Handler{
		Settings:     settings,
		Ledger:       book,
		Assets:       fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html></html>")}},
		PasswordHash: hash,
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func call(t *testing.T, server *httptest.Server, method, path, body string, headers http.Header) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, payload
}

func TestAdminPasswordlessMode(t *testing.T) {
	server := newAdminServer(t, nil)

	status, payload := call(t, server, "GET", "/admin/session", "", nil)
	if status != 200 {
		t.Fatalf("session status = %d: %s", status, payload)
	}
	var session struct {
		Authenticated bool
	}
	if err := json.Unmarshal(payload, &session); err != nil {
		t.Fatal(err)
	}
	if !session.Authenticated {
		t.Fatalf("passwordless session = %+v", session)
	}

	if status, payload := call(t, server, "GET", "/admin/summary", "", nil); status != 200 {
		t.Fatalf("summary without credentials = %d: %s", status, payload)
	}
	if status, payload := call(t, server, "GET", "/admin/settings/gateway", "", nil); status != 200 {
		t.Fatalf("settings without credentials = %d: %s", status, payload)
	}
	if status, payload := call(t, server, "PUT", "/admin/settings/theme", `{"value":{},"revision":0}`,
		http.Header{"Origin": {"https://other.example.test"}}); status != 403 {
		t.Fatalf("cross-origin write = %d: %s", status, payload)
	}
	if status, payload := call(t, server, "POST", "/admin/login", `{"password":""}`,
		http.Header{"Origin": {server.URL}}); status != 200 {
		t.Fatalf("passwordless login = %d: %s", status, payload)
	}

	request := httptest.NewRequest(http.MethodPut, "http://gateway.example.test/admin/settings/gateway",
		strings.NewReader(`{"value":{},"revision":1}`))
	request.RemoteAddr = "192.0.2.10:1234"
	request.Header.Set("X-Forwarded-For", "198.51.100.20")
	request.Header.Set("Origin", "http://gateway.example.test")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.Config.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("remote passwordless settings write = %d: %s", response.Code, response.Body.String())
	}
}

func TestAdminLoginRequiresPasswordWhenConfigured(t *testing.T) {
	const password = "configured-admin-password"
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"gateway":{},"admin_password":"`+password+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := adminPasswordHash(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	server := newAdminServer(t, hash)

	status, payload := call(t, server, "GET", "/admin/session", "", nil)
	var session struct {
		Authenticated bool
	}
	if err := json.Unmarshal(payload, &session); err != nil || status != 200 {
		t.Fatalf("session = %d %s (%v)", status, payload, err)
	}
	if session.Authenticated {
		t.Fatalf("session authenticated without login: %+v", session)
	}
	if status, payload := call(t, server, "GET", "/admin/summary", "", nil); status != 401 {
		t.Fatalf("summary without login = %d: %s", status, payload)
	}
	if status, payload := call(t, server, "POST", "/admin/login", `{"password":"wrong"}`,
		http.Header{"Origin": {server.URL}}); status != 401 {
		t.Fatalf("wrong password = %d: %s", status, payload)
	}
	loginHeader := http.Header{"Origin": {server.URL}}
	status, payload = call(t, server, "POST", "/admin/login", `{"password":"`+password+`"}`, loginHeader)
	if status != 200 {
		t.Fatalf("login = %d: %s", status, payload)
	}
	var login struct {
		Authenticated bool
		CSRF          string
	}
	if err := json.Unmarshal(payload, &login); err != nil {
		t.Fatal(err)
	}
	if !login.Authenticated || login.CSRF == "" {
		t.Fatalf("login result = %+v", login)
	}
}

func TestAdminPasswordConfigOverridesLegacyFile(t *testing.T) {
	dir := t.TempDir()
	oldHash, err := bcrypt.GenerateFromPassword([]byte("old-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "admin.bcrypt"), oldHash, 0600); err != nil {
		t.Fatal(err)
	}
	if hash, err := adminPasswordHash(dir, legacyFiles{}); err != nil || string(hash) != string(oldHash) {
		t.Fatal("missing JSON file should preserve the configured legacy password")
	}
	for _, document := range []string{`{}`, `{"admin_password":""}`} {
		path := filepath.Join(dir, "config.json")
		if err := os.WriteFile(path, []byte(document), 0600); err != nil {
			t.Fatal(err)
		}
		files, err := readConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if hash, err := adminPasswordHash(dir, files); err != nil || len(hash) != 0 {
			t.Fatalf("config %s should disable password auth: %v", document, err)
		}
	}
}
