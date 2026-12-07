package ledger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type Budget struct {
	Monthly   decimal.Decimal    `json:"monthly_yuan"`
	ResetDay  int                `json:"reset_day"`
	ResetTime string             `json:"reset_time"`
	Balance   *BalanceAdjustment `json:"balance_adjustment,omitempty"`
}

type BalanceAdjustment struct {
	Yuan decimal.Decimal `json:"yuan"`
	AtUS int64           `json:"at_us"`
}

func (b Budget) Validate() error {
	if b.ResetDay < 1 || b.ResetDay > 31 || b.Monthly.IsNegative() {
		return fmt.Errorf("预算必须非负，重置日在 1 到 31 之间")
	}
	if b.Balance != nil && (b.Balance.Yuan.IsNegative() || b.Balance.AtUS <= 0) {
		return fmt.Errorf("当前剩余额度必须为非负数，且需要有效的调整时间")
	}
	if _, err := clock(b.ResetTime); err != nil {
		return fmt.Errorf("预算重置时间须为 HH:MM 或 HH:MM:SS")
	}
	return nil
}

func clock(s string) (time.Time, error) {
	for _, layout := range []string{"15:04:05", "15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("无效时间 %q", s)
}

func (b Budget) Cycle(now time.Time) (time.Time, time.Time) {
	now = now.In(time.Local)
	reset, _ := clock(b.ResetTime)
	boundary := func(offset int) time.Time {
		month := now.Month() + time.Month(offset)
		lastDay := time.Date(now.Year(), month+1, 0, 0, 0, 0, 0, now.Location()).Day()
		wall := time.Date(now.Year(), month, min(b.ResetDay, lastDay), reset.Hour(), reset.Minute(), reset.Second(), 0, time.UTC)
		return localWall(wall)
	}
	current := boundary(0)
	if now.Before(current) {
		return boundary(-1), current
	}
	return current, boundary(1)
}

// During a repeat use the first occurrence. During a gap advance to the
// first available wall time, using the same rule as the desktop ledger.
func localWall(wall time.Time) time.Time {
	_, before := wall.Add(-24 * time.Hour).In(time.Local).Zone()
	_, after := wall.Add(24 * time.Hour).In(time.Local).Zone()
	for minute := 0; minute <= 180; minute++ {
		target := wall.Add(time.Duration(minute) * time.Minute)
		var first time.Time
		for _, offset := range []int{before, after} {
			candidate := target.Add(-time.Duration(offset) * time.Second).In(time.Local)
			_, actual := candidate.Zone()
			if actual == offset && (first.IsZero() || candidate.Before(first)) {
				first = candidate
			}
		}
		if !first.IsZero() {
			return first
		}
	}
	return time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, time.Local)
}

type rates struct {
	Input  decimal.Decimal  `json:"input"`
	Output decimal.Decimal  `json:"output"`
	Cache  *decimal.Decimal `json:"cache_read"`
}
type tier struct {
	rates
	Above int64 `json:"above"`
}

func (t *tier) UnmarshalJSON(data []byte) error {
	var fields struct {
		Above  int64            `json:"above"`
		Input  *decimal.Decimal `json:"input"`
		Output *decimal.Decimal `json:"output"`
		Cache  *decimal.Decimal `json:"cache_read"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.Above <= 0 || fields.Input == nil || fields.Output == nil {
		return fmt.Errorf("输入阶梯需要正整数阈值、输入单价和输出单价")
	}
	*t = tier{rates{*fields.Input, *fields.Output, fields.Cache}, fields.Above}
	return nil
}

type rateRule struct {
	rates
	Tiers   []tier           `json:"input_tiers"`
	Windows *[][]string      `json:"peak_windows"`
	Offpeak *decimal.Decimal `json:"offpeak_multiplier"`
	Peak    *decimal.Decimal `json:"peak_multiplier,omitempty"`
}
type Pricing struct {
	Currency string              `json:"currency"`
	Per      decimal.Decimal     `json:"per"`
	Models   map[string]rateRule `json:"models"`
}

func ParsePricing(data []byte) (*Pricing, error) {
	if data = bytes.TrimSpace(data); len(data) == 0 || data[0] != '{' {
		return nil, fmt.Errorf("费率必须是 JSON 对象")
	}
	var document struct {
		Currency string                     `json:"currency"`
		Per      decimal.Decimal            `json:"per"`
		Models   map[string]json.RawMessage `json:"models"`
	}
	document.Per = decimal.NewFromInt(1_000_000)
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("费率格式无效: %w", err)
	}
	if !document.Per.IsPositive() {
		return nil, fmt.Errorf("计价单位必须大于零")
	}
	if document.Currency != "" && document.Currency != "credits" && document.Currency != "CNY" {
		return nil, fmt.Errorf("不支持计价货币 %q", document.Currency)
	}
	p := &Pricing{Currency: "CNY", Per: document.Per, Models: make(map[string]rateRule)}
	for model, raw := range document.Models {
		if strings.Contains(model, "*") {
			continue // Legacy wildcard rules no longer apply.
		}
		if strings.TrimSpace(model) == "" {
			return nil, fmt.Errorf("无效模型 ID %q", model)
		}
		var rule rateRule
		if err := json.Unmarshal(raw, &rule); err != nil {
			return nil, fmt.Errorf("模型 %s: %w", model, err)
		}
		rule, err := checkRule(rule, document.Currency != "CNY")
		if err != nil {
			return nil, fmt.Errorf("模型 %s: %w", model, err)
		}
		p.Models[model] = rule
	}
	return p, nil
}

var wallClock = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9](?::[0-5][0-9])?$`)

func validatePeak(windows [][]string, multiplier decimal.Decimal, legacy bool) error {
	if multiplier.IsNegative() || (!legacy && multiplier.GreaterThan(decimal.NewFromInt(1))) {
		return fmt.Errorf("谷时倍率超出范围")
	}
	for _, w := range windows {
		if len(w) != 2 || !wallClock.MatchString(w[0]) || !wallClock.MatchString(w[1]) || (!legacy && seconds(w[0]) == seconds(w[1])) {
			return fmt.Errorf("无效峰时时段 %v", w)
		}
	}
	return nil
}

func checkRule(rule rateRule, legacy bool) (rateRule, error) {
	if rule.Peak != nil && rule.Peak.IsNegative() {
		return rule, fmt.Errorf("峰时倍率必须非负")
	}
	multiplier := decimal.NewFromInt(1)
	if rule.Offpeak != nil {
		multiplier = *rule.Offpeak
	}
	var windows [][]string
	if rule.Windows != nil {
		windows = *rule.Windows
	}
	if err := validatePeak(windows, multiplier, legacy); err != nil {
		return rule, err
	}
	checkRates := func(r *rates) error {
		if r.Input.IsNegative() || r.Output.IsNegative() || (r.Cache != nil && r.Cache.IsNegative()) {
			return fmt.Errorf("费率必须非负")
		}
		if legacy {
			r.Input = r.Input.Shift(-2)
			r.Output = r.Output.Shift(-2)
			if r.Cache != nil {
				c := r.Cache.Shift(-2)
				r.Cache = &c
			}
		}
		return nil
	}
	if err := checkRates(&rule.rates); err != nil {
		return rule, err
	}
	sort.Slice(rule.Tiers, func(i, j int) bool { return rule.Tiers[i].Above < rule.Tiers[j].Above })
	var last int64 = -1
	for i := range rule.Tiers {
		t := &rule.Tiers[i]
		if t.Above <= last {
			return rule, fmt.Errorf("阶梯阈值必须为正整数且不能重复")
		}
		last = t.Above
		if err := checkRates(&t.rates); err != nil {
			return rule, err
		}
	}
	return rule, nil
}

func seconds(s string) int {
	t, _ := clock(s)
	return t.Hour()*3600 + t.Minute()*60 + t.Second()
}

type Charge struct {
	Input      decimal.Decimal `json:"input_yuan"`
	Output     decimal.Decimal `json:"output_yuan"`
	Cache      decimal.Decimal `json:"cache_yuan"`
	Total      decimal.Decimal `json:"yuan"`
	Multiplier decimal.Decimal `json:"multiplier"`
	Unit       decimal.Decimal `json:"per"`
	InputRate  decimal.Decimal `json:"input_price"`
	OutputRate decimal.Decimal `json:"output_price"`
	CacheRate  decimal.Decimal `json:"cache_price"`
	Peak       bool            `json:"peak"`
}

func (p *Pricing) Bill(model string, end time.Time, input, output, cached int64) Charge {
	rule := p.Models[model]
	rate := rule.rates
	for _, tier := range rule.Tiers {
		if input <= tier.Above {
			break
		}
		rate = tier.rates
	}
	var windows [][]string
	if rule.Windows != nil {
		windows = *rule.Windows
	}
	t := end.In(time.Local)
	second := t.Hour()*3600 + t.Minute()*60 + t.Second()
	peak := len(windows) == 0
	for _, pair := range windows {
		start, end := seconds(pair[0]), seconds(pair[1])
		if (start < end && start <= second && second < end) || (start > end && (second >= start || second < end)) {
			peak = true
			break
		}
	}
	multiplier := decimal.NewFromInt(1)
	if peak {
		if rule.Peak != nil {
			multiplier = *rule.Peak
		}
	} else if rule.Offpeak != nil {
		multiplier = *rule.Offpeak
	}
	cache := rate.Input
	if rate.Cache != nil {
		cache = *rate.Cache
	}
	cost := func(tokens int64, price decimal.Decimal) decimal.Decimal {
		return price.Mul(decimal.NewFromInt(tokens)).Mul(multiplier).DivRound(p.Per, 40)
	}
	a, b, c := cost(max(input-cached, 0), rate.Input), cost(output, rate.Output), cost(cached, cache)
	return Charge{a, b, c, a.Add(b).Add(c), multiplier, p.Per, rate.Input, rate.Output, cache, peak}
}
