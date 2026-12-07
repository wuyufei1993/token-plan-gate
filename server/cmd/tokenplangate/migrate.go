package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"tokenplangate/server/internal/config"
	"tokenplangate/server/internal/ledger"
)

type legacyFiles struct {
	state         config.State
	configPath    string
	adminPassword string
	ledgerPath    string
	pricingPath   string
	hasAllowlist  bool
}

func readConfig(path string) (legacyFiles, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return legacyFiles{}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return legacyFiles{}, err
	}
	state := config.Defaults()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return legacyFiles{}, fmt.Errorf("配置文件必须是一个 JSON 对象")
	}
	var adminPassword string
	if value, ok := fields["admin_password"]; ok {
		if err := json.Unmarshal(value, &adminPassword); err != nil {
			return legacyFiles{}, fmt.Errorf("admin_password 必须是字符串")
		}
	}
	if _, ok := fields["gateway"]; ok {
		if err := json.Unmarshal(raw, &state); err != nil {
			return legacyFiles{}, err
		}
		return legacyFiles{state: state, configPath: abs, adminPassword: adminPassword, hasAllowlist: true}, nil
	}
	var old struct {
		Listen     config.Listen     `json:"listen"`
		Upstream   config.Upstream   `json:"upstream"`
		GatewayKey string            `json:"gateway_api_key"`
		Models     []string          `json:"model_allowlist"`
		Aliases    map[string]string `json:"model_map"`
		Pricing    string            `json:"pricing_file"`
		DB         string            `json:"db_file"`
		Web        []string          `json:"_web_settings"`
	}
	old.Listen, old.Upstream = state.Gateway.Listen, state.Gateway.Upstream
	old.Upstream.APIKey = ""
	old.Upstream.BaseURL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	old.Pricing, old.DB = "pricing.json", "ledger.db"
	old.Models, old.Aliases = []string{}, map[string]string{}
	if err := json.Unmarshal(raw, &old); err != nil {
		return legacyFiles{}, err
	}
	saved := func(name string) bool {
		for _, field := range old.Web {
			if field == name {
				return true
			}
		}
		return false
	}

	if !saved("gateway") {
		if v := os.Getenv("TOKENPLAN_BASE_URL"); v != "" {
			old.Upstream.BaseURL = v
		}
		if v := os.Getenv("TOKENPLAN_API_KEY"); v != "" {
			old.Upstream.APIKey = v
		}
		if v := os.Getenv("GATEWAY_API_KEY"); v != "" && !saved("gateway_api_key") {
			old.GatewayKey = v
		}
	} else if old.GatewayKey == "" {
		old.GatewayKey = "sk-" + rand.Text()
	}
	if old.GatewayKey == "" {
		old.GatewayKey = state.Gateway.APIKey
	}

	if old.Upstream.Extra == nil {
		old.Upstream.Extra = map[string]any{}
	}
	if old.Models == nil {
		old.Models = []string{}
	}
	if old.Aliases == nil {
		old.Aliases = map[string]string{}
	}
	state.Gateway = config.Gateway{Listen: old.Listen, Upstream: old.Upstream, APIKey: old.GatewayKey}
	state.Models = config.Models{Allowlist: old.Models, Map: old.Aliases}
	if value := fields["budget"]; len(value) > 0 {
		if err := json.Unmarshal(value, &state.Budget); err != nil {
			return legacyFiles{}, err
		}

		var budget struct {
			Monthly *decimal.Decimal `json:"monthly_yuan"`
			Credits *decimal.Decimal `json:"monthly_credits"`
		}

		if err := json.Unmarshal(value, &budget); err != nil {
			return legacyFiles{}, err
		}
		if budget.Monthly == nil && budget.Credits != nil {
			state.Budget.Monthly = budget.Credits.Shift(-2)
		}
	}
	if value := fields["retention"]; len(value) > 0 {
		if err := json.Unmarshal(value, &state.Retention); err != nil {
			return legacyFiles{}, err
		}
	}
	if value := fields["sub2api"]; len(value) > 0 {
		if err := json.Unmarshal(value, &state.Sync); err != nil {
			return legacyFiles{}, err
		}
	}
	resolve := func(relative string) string {
		if filepath.IsAbs(relative) {
			return relative
		}
		return filepath.Join(filepath.Dir(abs), relative)
	}
	if err := state.Budget.Validate(); err != nil {
		return legacyFiles{}, err
	}
	if err := state.Retention.Validate(); err != nil {
		return legacyFiles{}, err
	}
	_, hasAllowlist := fields["model_allowlist"]
	return legacyFiles{
		state: state, configPath: abs, adminPassword: adminPassword,
		ledgerPath: resolve(old.DB), pricingPath: resolve(old.Pricing), hasAllowlist: hasAllowlist,
	}, nil
}

func migrate(ctx context.Context, destination, path string, apply bool) error {
	files, err := readConfig(path)
	if err != nil {
		return err
	}
	if files.ledgerPath == "" {
		return fmt.Errorf("历史迁移需要探索版配置文件")
	}
	state := files.state
	legacyRates, err := os.ReadFile(files.pricingPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(legacyRates) > 0 {
		state.Rates = legacyRates
	}
	rates, err := ledger.ParsePricing(state.Rates)
	if err != nil {
		return err
	}
	start, end := state.Budget.Cycle(time.Now())
	report, err := (*ledger.Store)(nil).ImportLegacy(ctx, files.ledgerPath, start, end, true)
	if err != nil {
		return err
	}
	if !files.hasAllowlist {
		selected := map[string]bool{}
		for _, id := range report.Models {
			selected[id] = true
		}
		if len(legacyRates) > 0 {
			for id := range rates.Models {
				if !strings.Contains(id, "*") {
					selected[id] = true
				}
			}
		}
		for id := range selected {
			state.Models.Allowlist = append(state.Models.Allowlist, id)
		}
		sort.Strings(state.Models.Allowlist)
	}
	for alias, id := range state.Models.Map {
		found := false
		for _, selected := range state.Models.Allowlist {
			if id == selected {
				found = true
				break
			}
		}
		if !found {
			delete(state.Models.Map, alias)
		}
	}
	stateFile := files.configPath + ".sub2api-state.json"
	_, stateErr := os.Stat(stateFile)
	if stateErr != nil && !errors.Is(stateErr, os.ErrNotExist) {
		return stateErr
	}
	if apply {
		target := filepath.Join(destination, "gateway.sqlite")
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			stage, err := os.MkdirTemp(destination, ".migration-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(stage)
			book, settings, err := open(ctx, stage, state)
			if err != nil {
				return err
			}
			worker, err := newSync(book, settings)
			if err == nil {
				err = worker.ImportLegacy(ctx, stateFile)
			}
			if err == nil {
				report, err = book.ImportLegacy(ctx, files.ledgerPath, start, end, false)
			}
			if err == nil {
				_, err = book.DB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
			}
			err = errors.Join(err, book.DB.Close())
			if err != nil {
				return err
			}
			if err = os.Rename(filepath.Join(stage, "gateway.sqlite"), target); err != nil {
				return err
			}
		} else {
			if err != nil {
				return err
			}
			book, err := ledger.Open(ctx, target)
			if err != nil {
				return err
			}
			defer book.DB.Close()
			var present int
			if err = book.DB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='legacy_imports'").Scan(&present); err != nil {
				return err
			}
			if present == 0 {
				return fmt.Errorf("目标目录已有 TokenPlanGate 账本。请使用新的数据目录进行首次迁移")
			}
			report, err = book.ImportLegacy(ctx, files.ledgerPath, start, end, false)
			if err != nil {
				return err
			}
		}
	}
	output := map[string]any{"ledger": report, "models": state.Models.Allowlist, "aliases": state.Models.Map,
		"upstream_key_set": state.Gateway.Upstream.APIKey != "", "sub2api_key_set": state.Sync.APIKey != "",
		"sub2api_state_found": stateErr == nil, "cycle_start": start, "cycle_end": end}
	return json.NewEncoder(os.Stdout).Encode(output)
}
