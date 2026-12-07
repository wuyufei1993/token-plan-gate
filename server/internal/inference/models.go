package inference

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

type modelCatalog struct {
	mu                   sync.Mutex
	baseURL, upstreamKey string
	expires              time.Time
	items                []map[string]any
}

type modelHTTPError struct {
	status int
}

func (e *modelHTTPError) Error() string {
	return fmt.Sprintf("upstream /models: %d", e.status)
}

// Models refreshes the full upstream catalog used by the management and inference routes.
func (h *Handler) Models(ctx context.Context, config Config) ([]map[string]any, error) {
	return h.loadModels(ctx, config, true)
}

func (h *Handler) loadModels(ctx context.Context, config Config, refresh bool) ([]map[string]any, error) {
	h.catalog.mu.Lock()
	defer h.catalog.mu.Unlock()
	if !refresh && h.catalog.baseURL == config.BaseURL && h.catalog.upstreamKey == config.UpstreamKey &&
		time.Now().Before(h.catalog.expires) {
		return h.catalog.items, nil
	}
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout(config))
	defer cancel()
	items, err := h.fetchModels(ctx, config)
	if err != nil {
		return nil, err
	}
	h.catalog.baseURL, h.catalog.upstreamKey = config.BaseURL, config.UpstreamKey
	h.catalog.items, h.catalog.expires = items, time.Now().Add(30*time.Second)
	return items, nil
}

func (h *Handler) fetchModels(ctx context.Context, config Config) ([]map[string]any, error) {
	items := []map[string]any{}
	seen, cursors := map[string]bool{}, map[string]bool{}
	after := ""
	for range 50 {
		path := "/models"
		if after != "" {
			path += "?" + url.Values{"after": []string{after}}.Encode()
		}
		resp, err := h.open(ctx, config, path, nil, false)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return nil, &modelHTTPError{resp.StatusCode}
		}
		document, err := decodeObject(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		data, ok := document["data"].([]any)
		if !ok {
			return nil, errors.New("上游模型列表格式无效")
		}
		for _, raw := range data {
			item := object(raw)
			id := str(item["id"])
			if id != "" && !seen[id] {
				items = append(items, item)
				seen[id] = true
			}
		}
		if !truthy(document["has_more"]) {
			return items, nil
		}
		after = str(document["last_id"])
		if after == "" || cursors[after] {
			return nil, errors.New("上游模型列表分页无效")
		}
		cursors[after] = true
	}
	return nil, errors.New("上游模型列表分页超限")
}

func (h *Handler) serveModels(w http.ResponseWriter, r *http.Request, config Config) {
	protocol := responses
	if r.Header.Get("Anthropic-Version") != "" {
		protocol = messages
	}
	w.Header().Set("Cache-Control", "no-store")
	if !authorized(r, config.GatewayKey) {
		sendJSON(w, 401, encode(protocolError(protocol, 401, "invalid gateway api key", nil)))
		return
	}
	items, err := h.Models(r.Context(), config)
	if err != nil {
		status, code := 502, any(nil)
		message := "upstream /models unreachable: " + err.Error()
		var httpError *modelHTTPError
		if errors.As(err, &httpError) {
			status, code = mappedHTTPStatus(httpError.status), httpError.status
			message = httpError.Error()
		}
		sendJSON(w, status, encode(protocolError(protocol, status, message, code)))
		return
	}
	upstream := map[string]map[string]any{}
	ids := make([]string, 0, len(items)+len(config.ModelMap))
	for _, item := range items {
		id := str(item["id"])
		if slices.Contains(config.AllowedModels, id) {
			upstream[id] = item
			ids = append(ids, id)
		}
	}
	selected := maps.Clone(upstream)
	aliases := slices.Sorted(maps.Keys(config.ModelMap))
	for _, alias := range aliases {
		model, exists := upstream[config.ModelMap[alias]]
		if !exists {
			delete(selected, alias)
			continue
		}
		if _, exists := selected[alias]; !exists {
			ids = append(ids, alias)
		}
		selected[alias] = maps.Clone(model)
		selected[alias]["id"] = alias
	}
	data := []map[string]any{}
	for _, id := range ids {
		item, exists := selected[id]
		if !exists {
			continue
		}
		if protocol == messages {
			item = map[string]any{"id": id, "type": "model", "display_name": id, "created_at": "1970-01-01T00:00:00Z"}
		}
		data = append(data, item)
	}
	result := map[string]any{"data": data}
	if protocol == messages {
		result["has_more"] = false
		result["first_id"], result["last_id"] = nil, nil
		if len(data) != 0 {
			result["first_id"], result["last_id"] = data[0]["id"], data[len(data)-1]["id"]
		}
	} else {
		result["object"] = "list"
	}
	sendJSON(w, 200, encode(result))
}
