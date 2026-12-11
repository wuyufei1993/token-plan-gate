package config

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"

	"tokenplangate/contracts/reference"
	"tokenplangate/server/internal/inference"
	"tokenplangate/server/internal/ledger"
	"tokenplangate/server/internal/sub2api"
)

type Listen struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

func (l Listen) Address() string { return net.JoinHostPort(l.Host, strconv.Itoa(l.Port)) }

type Upstream struct {
	BaseURL string         `json:"base_url"`
	APIKey  string         `json:"api_key"`
	Timeout int            `json:"timeout_seconds"`
	Extra   map[string]any `json:"extra_body"`
}
type Gateway struct {
	Listen   Listen   `json:"listen"`
	Upstream Upstream `json:"upstream"`
	APIKey   string   `json:"gateway_api_key"`
}
type Models struct {
	Allowlist []string          `json:"allowlist"`
	Map       map[string]string `json:"model_map"`
}
type State struct {
	Gateway                 Gateway          `json:"gateway"`
	Models                  Models           `json:"models"`
	Rates                   json.RawMessage  `json:"pricing"`
	Budget                  ledger.Budget    `json:"budget"`
	Retention               ledger.Retention `json:"retention"`
	Sync                    sub2api.Settings `json:"sub2api"`
	Revisions               map[string]int64 `json:"revisions"`
	PeakDefaultsInitialized bool             `json:"peak_defaults_initialized"`
	CaptureDefaultApplied   bool             `json:"capture_default_applied"`
	Price                   *ledger.Pricing  `json:"-"`
}

func (s *State) Inference() inference.Config {
	u := s.Gateway.Upstream
	return inference.Config{BaseURL: u.BaseURL, UpstreamKey: u.APIKey, GatewayKey: s.Gateway.APIKey, Timeout: time.Duration(u.Timeout) * time.Second, ExtraJSON: u.Extra, AllowedModels: s.Models.Allowlist, ModelMap: s.Models.Map, CaptureBytes: s.Retention.CaptureBytes()}
}

func Defaults() State {
	upstream := os.Getenv("TOKENPLAN_BASE_URL")
	if upstream == "" {
		upstream = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	}
	key := os.Getenv("GATEWAY_API_KEY")
	if !validKey(key) {
		key = newKey()
	}
	var rates map[string]json.RawMessage
	_ = json.Unmarshal(reference.Pricing, &rates)
	delete(rates, "catalog")
	raw, _ := json.Marshal(rates)
	return State{
		Gateway: Gateway{Listen: Listen{Host: "127.0.0.1", Port: 8300}, APIKey: key, Upstream: Upstream{BaseURL: upstream, APIKey: os.Getenv("TOKENPLAN_API_KEY"), Timeout: 300, Extra: map[string]any{}}},
		Models:  Models{Allowlist: []string{}, Map: map[string]string{}}, Rates: raw,
		Budget:    ledger.Budget{Monthly: decimal.NewFromInt(1000), ResetDay: 1, ResetTime: "00:00"},
		Retention: ledger.Retention{Days: 14, MaxMiB: 256, CaptureKiB: defaultCaptureKiB, MetadataDays: 90}, Sync: sub2api.Defaults(),
		Revisions: map[string]int64{"gateway": 1, "model-pricing": 1, "budget": 1, "retention": 1, "sub2api": 1},
	}
}

// defaultCaptureKiB 是单次采集的默认额度。带工具定义的 agent 请求正文常在 100 KiB 以上，
// 旧的 256 KiB 总量（正文与响应各 128 KiB）经常刚好卡在边界上，导致详情几乎不可用。
const defaultCaptureKiB = 1024

// legacyCaptureKiB 是上一版默认值，仅用于识别尚未调整过该设置的存量配置。
const legacyCaptureKiB = 256

func newKey() string { return "sk-" + rand.Text() }

func validKey(key string) bool { return strings.HasPrefix(key, "sk-") && len(key) > len("sk-") }

type Store struct {
	db      *sql.DB
	lock    sync.Mutex
	current atomic.Pointer[State]
}

func Open(ctx context.Context, db *sql.DB, defaults State) (*Store, error) {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS settings (id INTEGER PRIMARY KEY CHECK(id=1), document BLOB NOT NULL)`); err != nil {
		return nil, err
	}
	store := &Store{db: db}
	var saved []byte
	err := db.QueryRowContext(ctx, `SELECT document FROM settings WHERE id=1`).Scan(&saved)
	fresh := errors.Is(err, sql.ErrNoRows)
	changed := false
	state := defaults
	if !fresh {
		if err != nil {
			return nil, err
		}
		state = State{}
		if err = json.Unmarshal(saved, &state); err != nil {
			return nil, err
		}
	}
	if !validKey(state.Gateway.APIKey) {
		state.Gateway.APIKey = newKey()
		changed = true
	}
	state.Price, err = ledger.ParsePricing(state.Rates)
	if err != nil {
		return nil, err
	}
	state.Rates, err = canonicalRates(state.Rates, state.Price)
	if err != nil {
		return nil, err
	}
	if !state.PeakDefaultsInitialized {
		if !fresh {
			upgraded, err := addSavedPeakDefaults(state.Rates, state.Price)
			if err != nil {
				return nil, err
			}
			if upgraded != nil {
				state.Rates = upgraded
				state.Price, err = ledger.ParsePricing(state.Rates)
				if err != nil {
					return nil, err
				}
				if state.Revisions == nil {
					state.Revisions = make(map[string]int64)
				}
				state.Revisions["model-pricing"]++
			}
		}
		state.PeakDefaultsInitialized = true
		changed = true
	}
	// 旧默认 256 KiB 卡在多数 agent 请求的正文边界上，会把详情压成无效内容。
	// 只迁移「仍是旧默认值」的配置：用户主动改成别的数字说明有自己的取舍，不能覆盖。
	if !state.CaptureDefaultApplied {
		if !fresh && state.Retention.CaptureKiB == legacyCaptureKiB {
			state.Retention.CaptureKiB = defaultCaptureKiB
			if state.Revisions == nil {
				state.Revisions = make(map[string]int64)
			}
			state.Revisions["retention"]++
		}
		state.CaptureDefaultApplied = true
		changed = true
	}
	if fresh || changed {
		if err = store.persist(ctx, &state); err != nil {
			return nil, err
		}
	}
	store.current.Store(&state)
	return store, nil
}

func (s *Store) persist(ctx context.Context, state *State) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings VALUES(1,?) ON CONFLICT(id) DO UPDATE SET document=excluded.document`, data)
	return err
}

func (s *Store) Snapshot() *State { return s.current.Load() }

type Document struct {
	Value    any   `json:"value"`
	Revision int64 `json:"revision"`
}

func group(section string) string {
	if section == "models" || section == "pricing" {
		return "model-pricing"
	}
	return section
}

var ErrSection = errors.New("设置分区不存在")
var ErrConflict = errors.New("设置已更新。请重新加载并核对草稿")
var ErrStorage = errors.New("保存设置失败")

func (s *State) Document(section string) (Document, error) {
	var value any
	switch section {
	case "gateway":
		g := s.Gateway
		value = map[string]any{"gateway_api_key_set": g.APIKey != "", "upstream": map[string]any{"base_url": g.Upstream.BaseURL, "api_key_set": g.Upstream.APIKey != "", "timeout_seconds": g.Upstream.Timeout, "extra_body": g.Upstream.Extra}}
	case "models":
		value = map[string]any{"allowlist": s.Models.Allowlist, "model_map": s.Models.Map, "pricing": s.Rates}
	case "pricing":
		value = s.Rates
	case "budget":
		value = s.Budget
	case "retention":
		value = s.Retention
	case "sub2api":
		value = s.Sync.Public()
	default:
		return Document{}, ErrSection
	}
	return Document{Value: value, Revision: s.Revisions[group(section)]}, nil
}

func (s *Store) Save(ctx context.Context, section string, revision int64, data json.RawMessage) (Document, error) {
	return s.update(ctx, section, revision, func(next *State) error {
		if len(data) == 0 || data[0] != '{' {
			return fmt.Errorf("value 必须是对象")
		}
		switch section {
		case "gateway":
			return gatewayUpdate(&next.Gateway, data)
		case "models":
			var input struct {
				Models
				Pricing json.RawMessage `json:"pricing"`
			}
			if err := json.Unmarshal(data, &input); err != nil {
				return err
			}
			if err := validateModels(input.Models); err != nil {
				return err
			}
			next.Models = input.Models
			if len(input.Pricing) != 0 {
				next.Rates = input.Pricing
			}
		case "budget":
			var input struct {
				Monthly   decimal.Decimal  `json:"monthly_yuan"`
				ResetDay  int              `json:"reset_day"`
				ResetTime string           `json:"reset_time"`
				Remaining *decimal.Decimal `json:"remaining_yuan"`
			}
			if err := json.Unmarshal(data, &input); err != nil {
				return err
			}
			next.Budget = ledger.Budget{Monthly: input.Monthly, ResetDay: input.ResetDay, ResetTime: input.ResetTime, Balance: next.Budget.Balance}
			if input.Remaining != nil {
				next.Budget.Balance = &ledger.BalanceAdjustment{Yuan: *input.Remaining, AtUS: time.Now().UnixMicro()}
			}
			return next.Budget.Validate()
		case "retention":
			next.Retention = ledger.Retention{}
			if err := json.Unmarshal(data, &next.Retention); err != nil {
				return err
			}
			return next.Retention.Validate()
		case "pricing":
			next.Rates = data
		default:
			return ErrSection
		}
		return nil
	})
}

func (s *Store) SaveSync(ctx context.Context, revision int64, settings sub2api.Settings) error {
	_, err := s.update(ctx, "sub2api", revision, func(next *State) error { next.Sync = settings; return nil })
	return err
}

func (s *Store) update(ctx context.Context, section string, revision int64, apply func(*State) error) (Document, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	current := s.Snapshot()
	if _, err := current.Document(section); err != nil {
		return Document{}, err
	}
	if revision != current.Revisions[group(section)] {
		return Document{}, ErrConflict
	}
	next := *current
	next.Revisions = make(map[string]int64, len(current.Revisions))
	for k, v := range current.Revisions {
		next.Revisions[k] = v
	}
	if err := apply(&next); err != nil {
		return Document{}, err
	}
	if section == "models" || section == "pricing" {
		var err error
		next.Price, err = ledger.ParsePricing(next.Rates)
		if err != nil {
			return Document{}, err
		}
		next.Rates, err = canonicalRates(next.Rates, next.Price)
		if err != nil {
			return Document{}, err
		}
	}
	next.Revisions[group(section)]++
	if err := s.persist(ctx, &next); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrStorage, err)
	}
	s.current.Store(&next)
	return next.Document(section)
}

func canonicalRates(raw json.RawMessage, parsed *ledger.Pricing) (json.RawMessage, error) {
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, err
	}
	if metadata == nil {
		return nil, fmt.Errorf("费率必须为对象")
	}
	if string(metadata["currency"]) == `"CNY"` {
		delete(metadata, "catalog")
		delete(metadata, "default")
		delete(metadata, "peak")
		models := make(map[string]json.RawMessage)
		if rawModels, ok := metadata["models"]; ok {
			if err := json.Unmarshal(rawModels, &models); err != nil {
				return nil, err
			}
		}
		if models == nil {
			models = make(map[string]json.RawMessage)
		}
		for id := range models {
			if _, ok := parsed.Models[id]; !ok {
				delete(models, id)
			}
		}
		var err error
		metadata["models"], err = json.Marshal(models)
		if err != nil {
			return nil, err
		}
		if len(metadata["per"]) == 0 || string(metadata["per"]) == "null" {
			metadata["per"], err = json.Marshal(parsed.Per)
			if err != nil {
				return nil, err
			}
		}
		return json.Marshal(metadata)
	}
	return json.Marshal(parsed)
}

func addSavedPeakDefaults(raw json.RawMessage, current *ledger.Pricing) (json.RawMessage, error) {
	defaults, err := ledger.ParsePricing(reference.Pricing)
	if err != nil || !current.Per.Equal(defaults.Per) {
		return nil, err
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	var models map[string]map[string]json.RawMessage
	if err := json.Unmarshal(document["models"], &models); err != nil {
		return nil, err
	}
	var catalog struct {
		Models map[string]map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(reference.Pricing, &catalog); err != nil {
		return nil, err
	}
	changed := false
	for id, rule := range current.Models {
		seed, ok := defaults.Models[id]
		if !ok || seed.Windows == nil || len(*seed.Windows) == 0 ||
			rule.Peak != nil || rule.Offpeak != nil || (rule.Windows != nil && len(*rule.Windows) > 0) {
			continue
		}
		if len(rule.Tiers) != 0 || !rule.Input.Equal(seed.Input) || !rule.Output.Equal(seed.Output) ||
			rule.Cache == nil || seed.Cache == nil || !rule.Cache.Equal(*seed.Cache) {
			continue
		}
		for _, field := range []string{"peak_windows", "peak_multiplier", "offpeak_multiplier"} {
			models[id][field] = catalog.Models[id][field]
		}
		changed = true
	}
	if !changed {
		return nil, nil
	}
	document["models"], err = json.Marshal(models)
	if err != nil {
		return nil, err
	}
	return json.Marshal(document)
}

func validateModels(m Models) error {
	if m.Allowlist == nil || m.Map == nil {
		return fmt.Errorf("allowlist 和 model_map 必须分别是数组和对象")
	}
	selected := map[string]bool{}
	for _, id := range m.Allowlist {
		if id == "" || strings.TrimSpace(id) != id || selected[id] {
			return fmt.Errorf("模型 ID 不能为空或重复")
		}
		selected[id] = true
	}
	for alias, target := range m.Map {
		if strings.TrimSpace(alias) != alias || alias == "" || !selected[target] || selected[alias] {
			return fmt.Errorf("别名 %q 必须唯一并指向已启用模型", alias)
		}
	}
	return nil
}

func validateGateway(g Gateway) error {
	if strings.TrimSpace(g.Listen.Host) == "" || g.Listen.Port < 1 || g.Listen.Port > 65535 {
		return fmt.Errorf("listen.port 或 listen.host 无效")
	}
	u, err := url.Parse(g.Upstream.BaseURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("upstream.base_url 必须是 HTTP(S) 地址")
	}
	if g.Upstream.Timeout < 1 || g.Upstream.Timeout > 3600 {
		return fmt.Errorf("upstream.timeout_seconds 必须在 1 到 3600 之间")
	}
	if g.Upstream.Extra == nil {
		return fmt.Errorf("upstream.extra_body 必须是 JSON 对象")
	}
	return nil
}

func gatewayUpdate(g *Gateway, data []byte) error {
	var input struct {
		Listen   json.RawMessage `json:"listen"`
		Upstream *struct {
			BaseURL *string         `json:"base_url"`
			APIKey  string          `json:"api_key"`
			Clear   bool            `json:"clear_api_key"`
			Timeout *int            `json:"timeout_seconds"`
			Extra   json.RawMessage `json:"extra_body"`
		} `json:"upstream"`
		Rotate bool `json:"rotate_key"`
		Clear  bool `json:"clear_upstream_key"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return err
	}
	if input.Listen != nil {
		return fmt.Errorf("请在配置文件中修改监听地址和端口，然后重启服务")
	}
	if u := input.Upstream; u != nil {
		old, _ := url.Parse(g.Upstream.BaseURL)
		if u.BaseURL != nil {
			g.Upstream.BaseURL = strings.TrimRight(strings.TrimSpace(*u.BaseURL), "/")
		}
		if u.Timeout != nil {
			g.Upstream.Timeout = *u.Timeout
		}
		if len(u.Extra) > 0 {
			var extra map[string]any
			if err := json.Unmarshal(u.Extra, &extra); err != nil {
				return fmt.Errorf("upstream.extra_body: %w", err)
			}
			g.Upstream.Extra = extra
		}
		if err := validateGateway(*g); err != nil {
			return err
		}
		changed, _ := url.Parse(g.Upstream.BaseURL)
		key := strings.TrimSpace(u.APIKey)
		clear := u.Clear || input.Clear
		if clear && key != "" {
			return fmt.Errorf("清除与替换 upstream.api_key 只能选一项")
		}
		if (old == nil || !strings.EqualFold(old.Host, changed.Host) || old.Scheme != changed.Scheme) && key == "" {
			return fmt.Errorf("更换上游地址时请填写对应的 upstream.api_key")
		}
		if clear {
			g.Upstream.APIKey = ""
		} else if key != "" {
			g.Upstream.APIKey = key
		}
	}
	if input.Clear && input.Upstream == nil {
		g.Upstream.APIKey = ""
	}
	if input.Rotate {
		g.APIKey = newKey()
	}
	return validateGateway(*g)
}
