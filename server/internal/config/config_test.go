package config

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestOpenFillsSavedTokenPlanPeakDefaults(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defaults := Defaults()
	store, err := Open(ctx, db, defaults)
	if err != nil {
		t.Fatal(err)
	}
	legacy := json.RawMessage(`{"currency":"CNY","per":1000000,"models":{
		"deepseek-v4-pro-0813":{"input":9,"output":27,"cache_read":0.9,"peak_windows":[]},
		"deepseek-v4.1-flash":{"input":2,"output":8,"cache_read":0.04,"peak_windows":[["09:00","17:00"]],"offpeak_multiplier":0.7},
		"qwen3.8-flash":{"input":1,"output":2.7,"cache_read":0.1}
	}}`)
	saved := *store.Snapshot()
	saved.Rates = legacy
	saved.PeakDefaultsInitialized = false
	if err := store.persist(ctx, &saved); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, db, defaults)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := store.Snapshot().Document("models")
	if err != nil {
		t.Fatal(err)
	}
	var rates struct {
		Models map[string]struct {
			Windows [][2]string `json:"peak_windows"`
			Peak    float64     `json:"peak_multiplier"`
			Offpeak float64     `json:"offpeak_multiplier"`
		} `json:"models"`
	}
	if err := json.Unmarshal(doc.Value.(map[string]any)["pricing"].(json.RawMessage), &rates); err != nil {
		t.Fatal(err)
	}
	rule := rates.Models["deepseek-v4-pro-0813"]
	if len(rule.Windows) != 1 || rule.Windows[0] != [2]string{"08:00", "22:00"} || rule.Peak != 1 || rule.Offpeak != 0.5 {
		t.Fatalf("模型设置缺少默认峰谷规则: %+v", rule)
	}
	custom := rates.Models["deepseek-v4.1-flash"]
	if len(custom.Windows) != 1 || custom.Windows[0] != [2]string{"09:00", "17:00"} || custom.Offpeak != 0.7 {
		t.Fatalf("自定义峰谷规则被修改: %+v", custom)
	}
	at := time.Date(2026, 12, 6, 22, 0, 0, 0, time.Local)
	if bill := store.Snapshot().Price.Bill("deepseek-v4-pro-0813", at, 1000, 0, 0); bill.Peak || bill.Multiplier.String() != "0.5" {
		t.Fatalf("账本未使用谷时倍率: %+v", bill)
	}
	if len(rates.Models["qwen3.8-flash"].Windows) != 0 {
		t.Fatal("自定义价格被应用了默认峰谷规则")
	}
	if _, err := store.Save(ctx, "pricing", doc.Revision, legacy); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, db, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if bill := store.Snapshot().Price.Bill("deepseek-v4-pro-0813", at, 1000, 0, 0); !bill.Peak || bill.Multiplier.String() != "1" {
		t.Fatalf("用户清除的峰谷规则在重启后再次生效: %+v", bill)
	}
}

// 旧默认 256 KiB 会把详情压成无效内容，升级时应提升到新默认值。
func TestOpenRaisesLegacyCaptureDefault(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defaults := Defaults()
	if _, err := Open(ctx, db, defaults); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		saved int
		want  int
	}{
		{"旧默认值会被提升", legacyCaptureKiB, defaultCaptureKiB},
		{"用户自定义值保持不动", 384, 384},
		{"用户主动关闭采集保持不动", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := Open(ctx, db, defaults)
			if err != nil {
				t.Fatal(err)
			}
			saved := *store.Snapshot()
			saved.Retention.CaptureKiB = tc.saved
			saved.CaptureDefaultApplied = false
			if err := store.persist(ctx, &saved); err != nil {
				t.Fatal(err)
			}
			store, err = Open(ctx, db, defaults)
			if err != nil {
				t.Fatal(err)
			}
			if got := store.Snapshot().Retention.CaptureKiB; got != tc.want {
				t.Fatalf("capture_kib = %d, want %d", got, tc.want)
			}
			if !store.Snapshot().CaptureDefaultApplied {
				t.Fatal("migration marker must be recorded")
			}
		})
	}
}

// 新建配置直接使用新默认值，且迁移标记已置位，避免后续重启再次改写。
func TestFreshInstallUsesNewCaptureDefault(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := Open(ctx, db, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Snapshot().Retention.CaptureKiB; got != defaultCaptureKiB {
		t.Fatalf("fresh capture_kib = %d, want %d", got, defaultCaptureKiB)
	}
	if !store.Snapshot().CaptureDefaultApplied {
		t.Fatal("fresh install must mark the migration as applied")
	}
	if got := store.Snapshot().Inference().CaptureBytes; got != defaultCaptureKiB*1024 {
		t.Fatalf("capture bytes = %d, want %d", got, defaultCaptureKiB*1024)
	}
}
