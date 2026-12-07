package sub2api

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	BaseURL     string      `json:"base_url"`
	APIKey      string      `json:"api_key,omitempty"`
	AccountID   int64       `json:"account_id"`
	AccountName string      `json:"account_name"`
	Enabled     bool        `json:"enabled"`
	MonthlyYuan json.Number `json:"monthly_yuan"`
	USDCNY      json.Number `json:"usd_cny"`
	CalibrateAt string      `json:"calibrate_at"`
}

func Defaults() Settings {
	return Settings{MonthlyYuan: "1000", USDCNY: "6.8", CalibrateAt: "04:00"}
}

func (s Settings) Public() map[string]any {
	s = s.withDefaults()
	var accountID any
	if s.AccountID > 0 {
		accountID = s.AccountID
	}
	return map[string]any{
		"base_url": s.BaseURL, "key_set": s.APIKey != "", "account_id": accountID, "account_name": s.AccountName,
		"enabled": s.Enabled, "monthly_yuan": s.MonthlyYuan, "usd_cny": s.USDCNY, "calibrate_at": s.CalibrateAt,
	}
}

func (s Settings) withDefaults() Settings {
	defaults := Defaults()
	if s.MonthlyYuan == "" {
		s.MonthlyYuan = defaults.MonthlyYuan
	}
	if s.USDCNY == "" {
		s.USDCNY = defaults.USDCNY
	}
	if s.CalibrateAt == "" {
		s.CalibrateAt = defaults.CalibrateAt
	}
	return s
}

type Update struct {
	Settings
	Action     string `json:"action"`
	ResetCycle int64  `json:"reset_cycle"`
}

func (s *Sync) Update(ctx context.Context, input Update, persist func(Settings) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.current().withDefaults()
	if input.Action == "confirm_reset" {
		return s.confirmReset(ctx, old, input.ResetCycle, persist)
	}
	base, key := input.BaseURL, input.APIKey
	if base == "" {
		base = old.BaseURL
	}
	if key == "" {
		key = old.APIKey
	}
	api, err := newClient(base, key)
	if err != nil {
		return err
	}
	fresh := old
	fresh.BaseURL, fresh.APIKey = api.base.String(), api.key
	switch input.Action {
	case "connect":
		if _, err := api.accounts(ctx, 1, ""); err != nil {
			return err
		}
		if fresh.BaseURL != old.BaseURL {
			fresh.AccountID, fresh.AccountName, fresh.Enabled = 0, "", false
		}
	case "", "save":
		if input.AccountID <= 0 {
			return errors.New("请先选择一个 Sub2API 账号")
		}
		if fresh.BaseURL != old.BaseURL {
			return errors.New("请先连接新的管理地址，再选择账号")
		}
		if _, _, _, err := quotaSettings(input.Settings); err != nil {
			return err
		}
		fresh.AccountID, fresh.Enabled = input.AccountID, input.Enabled
		fresh.MonthlyYuan, fresh.USDCNY, fresh.CalibrateAt = input.MonthlyYuan, input.USDCNY, input.CalibrateAt
		if fresh.Enabled || fresh.AccountID != old.AccountID || fresh.APIKey != old.APIKey {
			account, err := api.account(ctx, fresh.AccountID)
			if err != nil {
				return err
			}
			fresh.AccountName = account.Name
		}
	default:
		return errors.New("未知的 Sub2API 设置操作")
	}
	if err := persist(fresh); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Sync) Accounts(ctx context.Context, page int, search string) (AccountPage, error) {
	settings := s.current().withDefaults()
	api, err := newClient(settings.BaseURL, settings.APIKey)
	if err != nil {
		return AccountPage{}, err
	}
	return api.accounts(ctx, page, search)
}

func quotaSettings(settings Settings) (monthly, rate *big.Rat, calibration time.Time, err error) {
	monthly, err = amount(settings.MonthlyYuan.String())
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	rate, err = amount(settings.USDCNY.String())
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	cent := big.NewRat(1, 100)
	if rate.Cmp(cent) < 0 || rate.Cmp(big.NewRat(1_000, 1)) > 0 || new(big.Rat).Quo(monthly, rate).Cmp(cent) < 0 {
		return nil, nil, time.Time{}, errors.New("汇率须在 0.01 到 1000 之间，月额度至少须兑换 0.01 美元")
	}
	calibration, err = time.Parse("15:04", settings.CalibrateAt)
	if err != nil || len(settings.CalibrateAt) != 5 {
		return nil, nil, time.Time{}, errors.New("每日校准时间应为 HH:MM")
	}
	return monthly, rate, calibration, nil
}

func amount(value string) (*big.Rat, error) {
	result, err := decimalAmount(value)
	if err != nil {
		return nil, err
	}
	if result.Cmp(big.NewRat(100_000_000, 1)) > 0 {
		return nil, errors.New("金额或汇率超出范围")
	}
	return result, nil
}

func decimalAmount(value string) (*big.Rat, error) {
	// Rat also accepts fractions and prefixed integers, which are not JSON decimals.
	if len(value) == 0 || len(value) > 64 || !json.Valid([]byte(value)) || (value[0] != '-' && (value[0] < '0' || value[0] > '9')) {
		return nil, errors.New("金额或汇率格式无效")
	}
	if index := strings.IndexAny(value, "eE"); index >= 0 {
		exponent, err := strconv.Atoi(value[index+1:])
		if err != nil || exponent < -64 || exponent > 64 {
			return nil, errors.New("金额或汇率超出范围")
		}
	}
	result, ok := new(big.Rat).SetString(value)
	if !ok || result.Sign() < 0 {
		return nil, errors.New("金额或汇率超出范围")
	}
	return result, nil
}

func nativeLimit(value *big.Rat) string {
	precision := new(big.Rat).Mul(value, big.NewRat(100, 1))
	cents := new(big.Int).Quo(precision.Num(), precision.Denom())
	if cents.Sign() <= 0 {
		return "0.01"
	}
	return new(big.Rat).SetFrac(cents, big.NewInt(100)).FloatString(2)
}
