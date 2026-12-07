package ledger

import (
	"testing"
	"time"

	_ "time/tzdata"

	"github.com/shopspring/decimal"

	"tokenplangate/contracts/reference"
)

func TestTokenPlanPricingUsesLocalBoundaries(t *testing.T) {
	zone := time.FixedZone("test-local", -5*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	pricing, err := ParsePricing(reference.Pricing)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []struct {
		id, offpeak string
	}{
		{"qwen3.8-max", "0.4"},
		{"qwen3.8-flash", "0.4"},
		{"deepseek-v4-pro-0813", "0.5"},
		{"deepseek-v4-flash-0731", "0.5"},
		{"deepseek-v4.1-flash", "0.5"},
		{"deepseek-v4.1-flash-1017", "0.5"},
	} {
		for _, boundary := range []struct {
			hour, minute, second int
			peak                 bool
		}{
			{7, 59, 59, false},
			{8, 0, 0, true},
			{21, 59, 59, true},
			{22, 0, 0, false},
		} {
			at := time.Date(2026, 12, 6, boundary.hour, boundary.minute, boundary.second, 0, zone).UTC()
			want := model.offpeak
			if boundary.peak {
				want = "1"
			}
			charge := pricing.Bill(model.id, at, 1000, 200, 400)
			if charge.Peak != boundary.peak || charge.Multiplier.String() != want || !charge.Total.IsPositive() {
				t.Errorf("%s at %s: peak=%t, multiplier=%s, total=%s; want peak=%t, multiplier=%s, positive total",
					model.id, at, charge.Peak, charge.Multiplier, charge.Total, boundary.peak, want)
			}
		}
	}
}

func TestDecimalPricingAndCycle(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })
	raw := []byte(`{
   "currency":"CNY","per":1000000,
   "peak":{"windows":[["22:00","03:00"]],"offpeak_multiplier":0.5},
   "default":{"input":1},
   "models":{
     "test-*":{"input":99,"output":99},
     "test-a":{"input":10,"cache_read":2,"output":20,"input_tiers":[{"above":1000,"input":20,"cache_read":4,"output":40}],
       "peak_windows":[["22:00","03:00"]],"offpeak_multiplier":0.5,"peak_utc_offset_minutes":480},
     "test-fixed":{"input":10,"cache_read":2,"output":20}}
 }`)
	pricing, err := ParsePricing(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, model, want string
		hour              int
		input, cache      int64
	}{
		{"等于阈值", "test-a", "0.0108", 1, 1000, 400},
		{"刚过阈值", "test-a", "0.02162", 1, 1001, 400},
		{"谷时", "test-a", "0.0054", 3, 1000, 400},
		{"精确价且全天峰时", "test-fixed", "0.0108", 3, 1000, 400},
		{"缓存超过输入", "test-a", "0.0064", 1, 1000, 1200},
		{"旧前缀规则不生效", "test-other", "0", 3, 1000, 400},
		{"旧默认费率不生效", "unknown", "0", 3, 1000, 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			charge := pricing.Bill(test.model, time.Date(2026, 1, 3, test.hour, 0, 0, 0, zone), test.input, 200, test.cache)
			if charge.Total.String() != test.want {
				t.Fatalf("金额=%s，期望=%s", charge.Total, test.want)
			}
		})
	}
	budget := Budget{Monthly: decimal.NewFromInt(100), ResetDay: 31, ResetTime: "02:30:05"}
	start, end := budget.Cycle(time.Date(2026, 2, 28, 2, 30, 5, 0, zone))
	if start.Day() != 28 || end.Day() != 31 || start.Second() != 5 {
		t.Fatalf("短月周期 %v → %v", start, end)
	}
	budget.ResetDay = 8
	reset, _ := budget.Cycle(time.Date(2026, 3, 8, 4, 0, 0, 0, zone))
	if wall := reset.Format("2006-01-02 15:04:05"); wall != "2026-03-08 03:00:05" {
		t.Fatalf("夏令时周期起点 %s", wall)
	}
}
