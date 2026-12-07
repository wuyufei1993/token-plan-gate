package sub2api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestCalibrationAndPendingResetAfterRestart(t *testing.T) {
	ctx := t.Context()
	var lock sync.Mutex
	used, limit, resetCalls := 10, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		if r.Header.Get("X-API-Key") != "example-admin-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var data any
		switch r.URL.Path {
		case accountsPath + "/12":
			data = map[string]any{"id": 12, "type": "apikey", "extra": map[string]int{
				"quota_used": used, "quota_daily_used": used, "quota_weekly_used": used, "quota_limit": limit,
			}}
		case accountsPath + "/bulk-update":
			var payload struct {
				Extra struct {
					Limit float64 `json:"quota_limit"`
				} `json:"extra"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			limit = int(payload.Extra.Limit)
		case accountsPath + "/12/reset-quota":
			resetCalls++
			w.WriteHeader(http.StatusBadGateway)
			return
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer server.Close()
	settings := Defaults()
	settings.BaseURL, settings.APIKey, settings.AccountID, settings.Enabled = server.URL, "example-admin-key", 12, true
	settings.MonthlyYuan = "680"
	spent := "0"
	path := filepath.Join(t.TempDir(), "sub2api.db")
	openWorker := func() (*sql.DB, *Sync) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		worker, err := New(db, func() Settings { return settings }, func(_ context.Context, now time.Time) (Cycle, error) {
			start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
			return Cycle{Start: start, End: start.AddDate(0, 1, 0), ResetDay: 1, ResetTime: "00:00:00"}, nil
		}, func(context.Context, time.Time, time.Time) (string, error) { return spent, nil })
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		return db, worker
	}
	db, worker := openWorker()
	jan15 := time.Date(2026, time.January, 15, 5, 0, 0, 0, time.UTC)
	first := worker.Tick(ctx, jan15)
	if !first.OK || first.Quota == nil || first.Quota.LimitUSD != "100" {
		t.Fatalf("first takeover: %+v", first)
	}
	lock.Lock()
	used = 34
	lock.Unlock()
	spent = "136"
	secondDay := jan15.AddDate(0, 0, 1)
	calibrated := worker.Tick(ctx, secondDay)
	if !calibrated.OK || calibrated.Quota == nil || calibrated.Quota.LimitUSD != "104" || calibrated.Quota.RemainingCNY != "476.00" {
		t.Fatalf("daily calibration: %+v, quota %+v", calibrated, calibrated.Quota)
	}
	if rollback := worker.Tick(ctx, jan15); rollback.OK || rollback.Quota == nil || rollback.Quota.LimitUSD != "104" {
		t.Fatalf("clock rollback: %+v", rollback)
	}
	feb1 := time.Date(2026, time.February, 1, 5, 0, 0, 0, time.UTC)
	uncertain := worker.Tick(ctx, feb1)
	if uncertain.OK || uncertain.PendingReset == nil || uncertain.Quota == nil || uncertain.Quota.LimitUSD != "104" {
		t.Fatalf("uncertain reset: %+v", uncertain)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, worker = openWorker()
	defer db.Close()
	if restarted := worker.Tick(ctx, feb1.Add(time.Minute)); restarted.OK || restarted.PendingReset == nil {
		t.Fatalf("restart lost pending reset: %+v", restarted)
	}
	lock.Lock()
	calls := resetCalls
	used = 0
	lock.Unlock()
	if calls != 1 {
		t.Fatalf("reset was sent %d times", calls)
	}
	spent = "0"
	resolved := worker.Tick(ctx, feb1.Add(2*time.Minute))
	if !resolved.OK || resolved.PendingReset != nil || resolved.LastReset == 0 {
		t.Fatalf("reset readback: %+v", resolved)
	}
	lock.Lock()
	defer lock.Unlock()
	if resetCalls != 1 {
		t.Fatalf("readback caused another reset: %d", resetCalls)
	}
}

func TestAccountClientRejectsNonLoopbackAndRedirect(t *testing.T) {
	for _, address := range []string{"https://example.com", "http://127.0.0.1:0", "http://user@127.0.0.1", "http://[::1]/extra", "http://localhost/?test=true"} {
		if _, err := newClient(address, "key"); err == nil {
			t.Errorf("accepted %s", address)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			t.Error("client followed redirect")
		}
		http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	api, err := newClient(server.URL, "key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.accounts(t.Context(), 1, ""); err != statusError(http.StatusTemporaryRedirect) {
		t.Fatalf("redirect handling: %v", err)
	}
}

func TestImportAndConfirmPendingLegacyReset(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings := Defaults()
	settings.BaseURL, settings.APIKey, settings.AccountID, settings.Enabled = "http://127.0.0.1:8080", "example-key", 12, true
	worker, err := New(db, func() Settings { return settings }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "config.sub2api-state.json")
	old := `{"http://127.0.0.1:8080/12":{"cycle_start":123.0,"schedule":["UTC",1,"00:00:00"],
		"opening_usage_usd":"10","ledger_since":125.0,
		"reset":{"cycle_start":456.0,"target":"100.00","sent":{"quota_used":"34","quota_daily_used":"7","quota_weekly_used":"12"}}}}`
	if err := os.WriteFile(source, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := worker.ImportLegacy(ctx, source); err != nil {
		t.Fatal(err)
	}
	state, err := worker.load(ctx, settings.accountKey())
	if err != nil || state.Reset == nil || state.Reset.Sent["quota_weekly_used"] != "12" || state.Reset.Accepted {
		t.Fatalf("legacy state: %+v, %v", state, err)
	}
	confirm := Update{Action: "confirm_reset", ResetCycle: 456}
	if err := worker.Update(ctx, confirm, func(Settings) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := worker.ImportLegacy(ctx, source); err != nil {
		t.Fatal(err)
	}
	state, err = worker.load(ctx, settings.accountKey())
	if err != nil || state.Reset == nil || !state.Reset.Accepted {
		t.Fatalf("repeat import overwrote confirmation: %+v, %v", state, err)
	}
}
