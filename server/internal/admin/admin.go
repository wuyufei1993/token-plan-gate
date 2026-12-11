package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"tokenplangate/contracts/reference"
	"tokenplangate/server/internal/config"
	"tokenplangate/server/internal/inference"
	"tokenplangate/server/internal/ledger"
	"tokenplangate/server/internal/sub2api"
)

type Handler struct {
	Settings       *config.Store
	Ledger         *ledger.Store
	Inference      *inference.Handler
	Sync           *sub2api.Sync
	Assets         fs.FS
	PasswordHash   []byte
	Origin         string
	PublicURL      string
	RuntimeError   func() string
	RuntimeAddress func() string

	mu         sync.Mutex
	sessions   map[string]session
	loginSlots chan struct{}
}

type session struct {
	CSRF          string    `json:"csrf"`
	Authenticated bool      `json:"authenticated"`
	Expires       time.Time `json:"-"`
}

const cookieName = "tpg_admin"

func (h *Handler) lookup(r *http.Request) (string, session) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return "", session{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[cookie.Value]
	if !s.Expires.After(time.Now()) {
		delete(h.sessions, cookie.Value)
		return "", session{}
	}
	return cookie.Value, s
}

func (h *Handler) sameOrigin(r *http.Request) bool {
	value := r.Header.Get("Origin")
	if h.Origin != "" {
		return value == h.Origin
	}
	origin, err := url.Parse(value)
	if err != nil || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" || !strings.EqualFold(origin.Host, r.Host) {
		return false
	}
	if origin.Scheme == "https" {
		return true
	}
	if len(h.PasswordHash) == 0 {
		return origin.Scheme == "http"
	}
	ip := net.ParseIP(origin.Hostname())
	return origin.Scheme == "http" && (origin.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))
}

func (h *Handler) authorizeWrite(r *http.Request, s session) bool {
	if len(h.PasswordHash) == 0 {
		return h.sameOrigin(r)
	}
	return subtle.ConstantTimeCompare([]byte(s.CSRF), []byte(r.Header.Get("X-CSRF-Token"))) == 1 && h.sameOrigin(r)
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if !h.sameOrigin(r) {
		failure(w, 403, "请求来源无效")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := read(w, r, &body); err != nil {
		failure(w, 400, err.Error())
		return
	}
	if len(h.PasswordHash) > 0 {
		h.mu.Lock()
		if h.loginSlots == nil {
			h.loginSlots = make(chan struct{}, 2)
		}
		h.mu.Unlock()
		select {
		case h.loginSlots <- struct{}{}:
			defer func() { <-h.loginSlots }()
		default:
			failure(w, 429, "登录请求过多，请稍后再试")
			return
		}
		if bcrypt.CompareHashAndPassword(h.PasswordHash, []byte(body.Password)) != nil {
			failure(w, 401, "管理员密码错误")
			return
		}
	}
	token := rand.Text() + rand.Text()
	s := session{CSRF: rand.Text(), Authenticated: true, Expires: time.Now().Add(12 * time.Hour)}
	h.mu.Lock()
	if h.sessions == nil {
		h.sessions = map[string]session{}
	}
	for k, v := range h.sessions {
		if !v.Expires.After(time.Now()) {
			delete(h.sessions, k)
		}
	}
	if previous, err := r.Cookie(cookieName); err == nil {
		delete(h.sessions, previous.Value)
	}
	h.sessions[token] = s
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", Expires: s.Expires, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	send(w, 200, s)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	path := r.URL.Path
	if !strings.HasPrefix(path, "/admin/") && path != "/admin" {
		h.serveUI(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if path == "/admin/login" && r.Method == http.MethodPost {
		h.login(w, r)
		return
	}
	token, s := h.lookup(r)
	if len(h.PasswordHash) == 0 {
		s = session{CSRF: rand.Text(), Authenticated: true, Expires: time.Now().Add(12 * time.Hour)}
	}
	if path == "/admin/session" && r.Method == http.MethodGet {
		send(w, 200, s)
		return
	}
	if !s.Authenticated {
		failure(w, 401, "请先登录管理控制台")
		return
	}
	if r.Method != http.MethodGet && !h.authorizeWrite(r, s) {
		failure(w, 403, "请求来源或 CSRF 凭据无效")
		return
	}
	if path == "/admin/logout" && r.Method == http.MethodPost {
		h.mu.Lock()
		delete(h.sessions, token)
		h.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		send(w, 200, map[string]bool{"authenticated": false})
		return
	}
	h.operation(w, r)
}

func (h *Handler) serveUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		http.FileServerFS(h.Assets).ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/", "/requests", "/settings", "/usage", "/model-catalog", "/sync", "/billing", "/activity", "/gateway":
		index, err := fs.ReadFile(h.Assets, "index.html")
		if err != nil {
			http.Error(w, "Web 资源尚未构建", 503)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) operation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	path, method := r.URL.Path, r.Method
	state := h.Settings.Snapshot()
	q := r.URL.Query()
	var data any
	var err error
	status := http.StatusBadRequest
	switch {
	case method == "GET" && path == "/admin/runtime":
		address := h.PublicURL
		if address == "" {
			address = state.Gateway.Listen.Address()
			if h.RuntimeAddress != nil {
				address = h.RuntimeAddress()
			}
			address = "http://" + address
		}
		message := ""
		if h.RuntimeError != nil {
			message = h.RuntimeError()
		}
		data = map[string]any{"running": true, "address": address, "error": message}
	case method == "GET" && path == "/admin/gateway-key":
		data = map[string]string{"key": state.Gateway.APIKey}
	case method == "GET" && path == "/admin/models":
		var items []map[string]any
		items, err = h.Inference.Models(ctx, state.Inference())
		status = http.StatusBadGateway
		data = map[string]any{"items": items, "data": items}
	case method == "GET" && path == "/admin/price-catalog":
		data, err = catalog(q)
		status = http.StatusInternalServerError
	case method == "GET" && path == "/admin/pricing":
		data = state.Rates
	case method == "GET" && path == "/admin/clock":
		data = map[string]string{"now": time.Now().In(time.Local).Format(time.RFC3339)}
	case method == "GET" && path == "/admin/summary":
		data, err = h.Ledger.Summary(ctx, state.Budget, time.Now())
		status = http.StatusInternalServerError
	case method == "GET" && path == "/admin/trends":
		data, err = h.Ledger.Trends(ctx, time.Now())
		status = http.StatusInternalServerError
	case method == "GET" && path == "/admin/requests":
		data, err = h.Ledger.Requests(ctx, q)
		if !errors.Is(err, ledger.ErrFilter) {
			status = http.StatusInternalServerError
		}
	case method == "GET" && strings.HasPrefix(path, "/admin/requests/"):
		data, err = h.Ledger.Request(ctx, strings.TrimPrefix(path, "/admin/requests/"))
		status = http.StatusInternalServerError
	case method == "GET" && path == "/admin/sub2api/accounts":
		page := 1
		if raw := q.Get("page"); raw != "" {
			page, err = strconv.Atoi(raw)
		}
		if err == nil && page >= 1 {
			data, err = h.Sync.Accounts(ctx, page, q.Get("search"))
		} else {
			err = fmt.Errorf("账号页码无效")
		}
	case strings.HasPrefix(path, "/admin/settings/") && (method == "GET" || method == "PUT"):
		section := strings.TrimPrefix(path, "/admin/settings/")
		data, err = h.settings(w, r, section, state)
	default:
		failure(w, 404, "接口不存在")
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, config.ErrSection), errors.Is(err, sql.ErrNoRows):
			status, err = 404, fmt.Errorf("记录或设置不存在")
		case errors.Is(err, config.ErrConflict):
			status = 409
		case errors.Is(err, config.ErrStorage):
			status = 500
		}
		if status == 500 {
			slog.Error("管理操作失败", "path", path, "error", err)
			err = fmt.Errorf("管理操作失败，请查看服务器日志")
		}
		failure(w, status, err.Error())
		return
	}
	send(w, 200, data)
}

func (h *Handler) settings(w http.ResponseWriter, r *http.Request, section string, state *config.State) (any, error) {
	document, err := state.Document(section)
	if err != nil {
		return nil, err
	}
	if r.Method == "PUT" {
		var request struct {
			Value    json.RawMessage `json:"value"`
			Revision int64           `json:"revision"`
		}
		if err := read(w, r, &request); err != nil {
			return nil, err
		}
		if request.Revision != document.Revision {
			return nil, config.ErrConflict
		}
		if section != "sub2api" {
			return h.Settings.Save(r.Context(), section, request.Revision, request.Value)
		}
		var update sub2api.Update
		if err := json.Unmarshal(request.Value, &update); err != nil {
			return nil, err
		}
		if err := h.Sync.Update(r.Context(), update, func(value sub2api.Settings) error { return h.Settings.SaveSync(r.Context(), request.Revision, value) }); err != nil {
			return nil, err
		}
		document, _ = h.Settings.Snapshot().Document(section)
	}
	if section == "sub2api" {
		status := h.Sync.Status()
		return map[string]any{
			"value": document.Value, "revision": document.Revision, "status": status,
			"timezone": time.Local.String(), "times": syncTimes(status),
		}, nil
	}
	return document, nil
}

func syncTimes(status sub2api.Status) map[string]string {
	times := map[string]string{}
	add := func(name string, seconds int64) {
		if seconds != 0 {
			times[name] = time.Unix(seconds, 0).In(time.Local).Format(time.RFC3339)
		}
	}
	add("last_calibration", int64(status.LastCalibration))
	add("next_calibration", status.NextCalibration)
	add("last_reset", int64(status.LastReset))
	add("next_reset", status.NextReset)
	if status.Quota != nil {
		add("quota_updated_at", int64(status.Quota.UpdatedAt))
	}
	return times
}

func read(w http.ResponseWriter, r *http.Request, value any) error {
	defer r.Body.Close()
	parser := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := parser.Decode(value); err != nil {
		return fmt.Errorf("请求正文须为 1 MiB 内的有效 JSON: %w", err)
	}
	if parser.Decode(new(any)) != io.EOF {
		return fmt.Errorf("请求正文必须恰好包含一个 JSON 值")
	}
	return nil
}

func send(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func failure(w http.ResponseWriter, status int, message string) {
	send(w, status, map[string]any{"message": message, "error": map[string]any{"message": message, "code": status}})
}

func catalog(q url.Values) (any, error) {
	var data struct {
		Currency string                    `json:"currency"`
		Per      json.Number               `json:"per"`
		Models   map[string]map[string]any `json:"models"`
		Catalog  struct {
			Checked string                       `json:"checked_on"`
			Sources map[string]map[string]string `json:"sources"`
			Models  map[string]map[string]string `json:"models"`
		} `json:"catalog"`
	}
	if err := json.Unmarshal(reference.Pricing, &data); err != nil {
		return nil, err
	}
	models := map[string]bool{}
	for id := range data.Models {
		models[id] = true
	}
	for id := range data.Catalog.Models {
		models[id] = true
	}
	entry := func(id string) map[string]any {
		meta := data.Catalog.Models[id]
		key := meta["source"]
		if key == "" {
			key = "aliyun"
		}
		source := data.Catalog.Sources[key]
		var rates map[string]any
		if model := data.Models[id]; model != nil {
			rates = map[string]any{}
			for _, name := range []string{"input", "output", "cache_read", "input_tiers", "peak_windows", "peak_multiplier", "offpeak_multiplier"} {
				if value, ok := model[name]; ok {
					rates[name] = value
				}
			}
		}
		return map[string]any{"id": id, "label": source["label"], "url": source["url"], "note": meta["note"], "rates": rates}
	}
	result := map[string]any{"source": "official", "currency": data.Currency, "per": data.Per, "checked_on": data.Catalog.Checked}
	if selected, ok := q["model"]; ok {
		items := map[string]any{}
		for _, id := range selected {
			if models[id] {
				items[id] = entry(id)
			}
		}
		result["items"] = items
	} else {
		needle := strings.ToLower(strings.TrimSpace(q.Get("search")))
		keys := make([]string, 0, len(models))
		for id := range models {
			if strings.Contains(strings.ToLower(id), needle) {
				keys = append(keys, id)
			}
		}
		sort.Strings(keys)
		items := make([]map[string]any, 0, min(80, len(keys)))
		for _, id := range keys[:min(80, len(keys))] {
			items = append(items, entry(id))
		}
		result["items"], result["total"] = items, len(keys)
	}
	return result, nil
}
