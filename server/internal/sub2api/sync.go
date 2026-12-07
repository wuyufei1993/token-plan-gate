package sub2api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type Cycle struct {
	Start     time.Time
	End       time.Time
	ResetDay  int
	ResetTime string
}

type Quota struct {
	UsedUSD      json.Number `json:"used_usd"`
	LimitUSD     json.Number `json:"limit_usd"`
	USDCNY       json.Number `json:"usd_cny"`
	RemainingCNY json.Number `json:"remaining_cny"`
	UpdatedAt    float64     `json:"updated_at"`
}

type PendingReset struct {
	CycleStart int64             `json:"cycle_start"`
	Before     map[string]string `json:"before"`
}

type Status struct {
	Enabled         bool          `json:"enabled"`
	OK              bool          `json:"ok"`
	AccountID       int64         `json:"account_id"`
	Error           string        `json:"error,omitempty"`
	LastCalibration float64       `json:"last_calibration,omitempty"`
	LastReset       float64       `json:"last_reset,omitempty"`
	NextCalibration int64         `json:"next_calibration,omitempty"`
	NextReset       int64         `json:"next_reset,omitempty"`
	LimitUSD        json.Number   `json:"limit_usd,omitempty"`
	Quota           *Quota        `json:"quota,omitempty"`
	PendingReset    *PendingReset `json:"pending_reset,omitempty"`
	accountKey      string
}

type Sync struct {
	db      *sql.DB
	current func() Settings
	cycle   func(context.Context, time.Time) (Cycle, error)
	spend   func(context.Context, time.Time, time.Time) (string, error)
	mu      sync.Mutex
	wake    chan struct{}
	status  atomic.Pointer[Status]
}

func New(db *sql.DB, current func() Settings, cycle func(context.Context, time.Time) (Cycle, error),
	spend func(context.Context, time.Time, time.Time) (string, error)) (*Sync, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	return &Sync{db: db, current: current, cycle: cycle, spend: spend, wake: make(chan struct{}, 1)}, nil
}

func (s *Sync) Status() Status {
	settings := s.current().withDefaults()
	if current := s.status.Load(); settings.Enabled && current != nil && current.accountKey == settings.accountKey() {
		return *current
	}
	return Status{Enabled: settings.Enabled, AccountID: settings.AccountID}
}

func (s *Sync) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Sync) Run(ctx context.Context) {
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		s.Tick(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.wake:
		}
	}
}

func (settings Settings) accountKey() string {
	base := settings.BaseURL
	if api, err := newClient(base, settings.APIKey); err == nil {
		base = api.base.String()
	}
	return base + "/" + strconv.FormatInt(settings.AccountID, 10)
}

func (s *Sync) Tick(ctx context.Context, now time.Time) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.current().withDefaults()
	status := Status{Enabled: settings.Enabled, AccountID: settings.AccountID, accountKey: settings.accountKey()}
	if settings.Enabled {
		state, err := s.load(ctx, status.accountKey)
		if err == nil {
			state, err = s.synchronize(ctx, settings, now, state, &status)
		} else if prior := s.status.Load(); prior != nil && prior.accountKey == status.accountKey {
			status = *prior
		}
		if err != nil {
			status.Error = err.Error()
		}
		status.OK = err == nil
		if state.Snapshot != nil {
			status.Quota = state.Snapshot
		}
		status.LastCalibration, status.LastReset = state.LastCalibration, state.LastReset
		status.LimitUSD = json.Number(state.LimitUSD)
		if operation := state.Reset; operation != nil && operation.Sent != nil && !operation.Accepted {
			status.PendingReset = &PendingReset{CycleStart: operation.CycleStart, Before: operation.Sent}
		}
	}
	s.status.Store(&status)
	return status
}

func (s *Sync) synchronize(ctx context.Context, settings Settings, now time.Time, state accountState, status *Status) (accountState, error) {
	api, err := newClient(settings.BaseURL, settings.APIKey)
	if err != nil {
		return state, err
	}
	monthly, rate, calibration, err := quotaSettings(settings)
	if err != nil {
		return state, err
	}
	cycle, err := s.cycle(ctx, now)
	if err != nil {
		return state, err
	}
	start := cycle.Start.Unix()
	local := now.In(cycle.Start.Location())
	today := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, local.Location())
	due, next := dailyTime(today, calibration), dailyTime(today.AddDate(0, 0, 1), calibration)
	if due.After(now) {
		due, next = dailyTime(today.AddDate(0, 0, -1), calibration), due
	}
	status.NextCalibration, status.NextReset = next.Unix(), cycle.End.Unix()
	if state.Snapshot != nil && state.Snapshot.UpdatedAt > unixSeconds(now) {
		return state, errors.New("网关时钟早于上次同步时间，等待时钟恢复")
	}
	row, err := api.account(ctx, settings.AccountID)
	if err != nil {
		return state, err
	}
	if state.Reset != nil {
		state, row, err = s.rollover(ctx, api, row, status.accountKey, state, now)
		if err != nil {
			return state, err
		}
	}
	if state.OpeningUsage == "" || state.ResetDay != cycle.ResetDay || state.ResetTime != cycle.ResetTime || state.Location != local.Location().String() {
		used, err := row.value("quota_used")
		if err != nil {
			return state, err
		}
		state.ResetDay, state.ResetTime, state.Location = cycle.ResetDay, cycle.ResetTime, local.Location().String()
		state.CycleStart, state.OpeningUsage, state.LedgerSince = start, used, unixSeconds(now)
		state.Calibration, state.CalibrationDue, state.Signature = nil, 0, signature{}
		if err := s.save(ctx, status.accountKey, state); err != nil {
			return state, err
		}
	} else if state.CycleStart > start {
		return state, errors.New("网关时钟早于已同步的月度周期，等待时钟恢复")
	} else if state.CycleStart < start {
		state.Reset = &resetIntent{Target: nativeLimit(new(big.Rat).Quo(monthly, rate)), CycleStart: start}
		if err := s.save(ctx, status.accountKey, state); err != nil {
			return state, err
		}
		state, row, err = s.rollover(ctx, api, row, status.accountKey, state, now)
		if err != nil {
			return state, err
		}
	}
	currentSignature := signature{settings.MonthlyYuan.String(), settings.USDCNY.String(), settings.CalibrateAt}
	scheduled := due.Unix() >= start && state.CalibrationDue < due.Unix()
	if state.Calibration != nil || scheduled || state.Signature != currentSignature {
		state, row, err = s.calibrate(ctx, api, row, status.accountKey, state, cycle, now, due.Unix(), currentSignature, monthly, rate)
		if err != nil {
			return state, err
		}
	}
	used, err := row.value("quota_used")
	if err != nil {
		return state, err
	}
	limit, err := row.value("quota_limit")
	if err != nil {
		return state, err
	}
	usedAmount, _ := decimalAmount(used)
	limitAmount, _ := decimalAmount(limit)
	remaining := limitAmount.Sub(limitAmount, usedAmount)
	remaining.Mul(remaining, rate)
	state.Snapshot = &Quota{json.Number(used), json.Number(limit), settings.USDCNY, json.Number(remaining.FloatString(2)), unixSeconds(now)}
	return state, s.save(ctx, status.accountKey, state)
}

func (row account) value(key string) (string, error) {
	raw, exists := row.Extra[key]
	if !exists {
		return "0", nil
	}
	stringValue := string(raw)
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &stringValue); err != nil {
			return "", err
		}
	}
	if _, err := decimalAmount(stringValue); err != nil {
		return "", err
	}
	return stringValue, nil
}

func dailyTime(date, clock time.Time) time.Time {
	result := time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, date.Location())
	gap := clock.Hour()*60 + clock.Minute() - result.Hour()*60 - result.Minute()
	if gap > 0 {
		// A skipped local time can resolve to before the change. Shift forward by the gap.
		result = result.Add(time.Duration(gap) * time.Minute)
	}
	return result
}

func unixSeconds(t time.Time) float64 {
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

func fromUnixSeconds(seconds float64) time.Time {
	sec, frac := math.Modf(seconds)
	return time.Unix(int64(sec), int64(frac*1e9))
}
