package sub2api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const accountsPath = "/api/v1/admin/accounts"

var errUnsent = errors.New("未能连接 Sub2API 管理接口")

type statusError int

func (s statusError) Error() string { return fmt.Sprintf("Sub2API 管理接口返回 HTTP %d", s) }

type client struct {
	base *url.URL
	key  string
}

var adminHTTP = &http.Client{
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
			host, port, err := net.SplitHostPort(address)
			if err != nil || host != "localhost" {
				return dialer.DialContext(ctx, network, address)
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			if err == nil {
				return conn, nil
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort("::1", port))
		},
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	},
	Timeout: 10 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func newClient(base, key string) (client, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil ||
		parsed.Path != "" || parsed.ForceQuery || parsed.RawQuery != "" || strings.ContainsAny(base, "?#") ||
		strings.ContainsFunc(base, unicode.IsSpace) {
		return client{}, errors.New("请填写 Sub2API 的本机 HTTP(S) 管理地址和端口")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return client{}, errors.New("Sub2API 管理地址须使用 127.0.0.1、localhost 或 [::1]")
	}
	port := parsed.Port()
	if port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return client{}, errors.New("Sub2API 管理端口无效")
		}
		parsed.Host = net.JoinHostPort(host, strconv.FormatUint(number, 10))
	} else {
		parsed.Host = host
		if host == "::1" {
			parsed.Host = "[::1]"
		}
	}
	if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r < 33 || r > 126 }) {
		return client{}, errors.New("请填写有效的 Sub2API 管理 Key")
	}
	return client{base: parsed, key: key}, nil
}

func (c client) request(ctx context.Context, path string, query url.Values, payload, dest any) error {
	target := *c.base
	target.Path = accountsPath + path
	target.RawQuery = query.Encode()
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
		method = http.MethodPost
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return err
	}
	request.Header.Set("X-API-Key", c.key)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := adminHTTP.Do(request)
	if err != nil {
		var networkError *net.OpError
		var certificateError *tls.CertificateVerificationError
		if (errors.As(err, &networkError) && networkError.Op == "dial") || errors.As(err, &certificateError) {
			return errUnsent
		}
		return errors.New("连接 Sub2API 管理接口失败或超时")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return statusError(response.StatusCode)
	}
	const maxResponse = 2 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return errors.New("Sub2API 管理接口响应无效")
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 || len(envelope.Data) == 0 {
		return errors.New("Sub2API 管理接口拒绝请求或响应无效")
	}
	if dest != nil && json.Unmarshal(envelope.Data, dest) != nil {
		return errors.New("Sub2API 管理接口数据格式不兼容")
	}
	return nil
}

type Account struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Status   string `json:"status"`
}

type account struct {
	Account
	Type  string                     `json:"type"`
	Extra map[string]json.RawMessage `json:"extra"`
}

type AccountPage struct {
	Items []Account `json:"items"`
	Pages int       `json:"pages"`
}

func (c client) accounts(ctx context.Context, page int, search string) (AccountPage, error) {
	searchRunes := []rune(strings.TrimSpace(search))
	query := url.Values{
		"page": {strconv.Itoa(max(1, page))}, "page_size": {"50"}, "type": {"apikey"},
		"search": {string(searchRunes[:min(len(searchRunes), 200)])},
	}
	var data struct {
		Items []account `json:"items"`
		Pages int       `json:"pages"`
	}
	if err := c.request(ctx, "", query, nil, &data); err != nil {
		return AccountPage{}, err
	}
	if data.Items == nil || data.Pages < 0 {
		return AccountPage{}, errors.New("Sub2API 账号分页格式不兼容")
	}
	result := AccountPage{Items: []Account{}, Pages: max(1, data.Pages)}
	for _, row := range data.Items {
		if row.ID > 0 && row.Type == "apikey" {
			result.Items = append(result.Items, row.Account)
		}
	}
	return result, nil
}

func (c client) account(ctx context.Context, id int64) (account, error) {
	var data account
	if err := c.request(ctx, "/"+strconv.FormatInt(id, 10), nil, nil, &data); err != nil {
		return account{}, err
	}
	if id <= 0 || data.ID != id || data.Type != "apikey" {
		return account{}, errors.New("Sub2API 账号 ID 或类型不匹配")
	}
	return data, nil
}

func (c client) setLimit(ctx context.Context, id int64, target string) error {
	return c.request(ctx, "/bulk-update", nil, map[string]any{
		"account_ids": []int64{id}, "extra": map[string]json.Number{"quota_limit": json.Number(target)},
	}, nil)
}

func (c client) reset(ctx context.Context, id int64) error {
	return c.request(ctx, "/"+strconv.FormatInt(id, 10)+"/reset-quota", nil, struct{}{}, nil)
}
