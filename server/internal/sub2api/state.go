package sub2api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const schema = `CREATE TABLE IF NOT EXISTS sub2api_state (
	account_key TEXT PRIMARY KEY,
	state TEXT NOT NULL
)`

type signature struct {
	MonthlyYuan string `json:"monthly_yuan"`
	USDCNY      string `json:"usd_cny"`
	CalibrateAt string `json:"calibrate_at"`
}

type calibrationIntent struct {
	Target    string    `json:"target"`
	Due       int64     `json:"due"`
	Signature signature `json:"quota_settings"`
}

type resetIntent struct {
	Target     string            `json:"target"`
	CycleStart int64             `json:"cycle_start"`
	Sent       map[string]string `json:"sent,omitempty"`
	Accepted   bool              `json:"accepted,omitempty"`
}

type accountState struct {
	ResetDay        int                `json:"reset_day"`
	ResetTime       string             `json:"reset_time"`
	Location        string             `json:"location"`
	CycleStart      int64              `json:"cycle_start"`
	OpeningUsage    string             `json:"opening_usage_usd"`
	LedgerSince     float64            `json:"ledger_since"`
	Calibration     *calibrationIntent `json:"calibration,omitempty"`
	CalibrationDue  int64              `json:"calibration_due"`
	LastCalibration float64            `json:"last_calibration"`
	LastReset       float64            `json:"last_reset"`
	LimitUSD        string             `json:"limit_usd"`
	Signature       signature          `json:"quota_settings"`
	Reset           *resetIntent       `json:"reset,omitempty"`
	Snapshot        *Quota             `json:"snapshot,omitempty"`
}

func (s *Sync) load(ctx context.Context, key string) (accountState, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT state FROM sub2api_state WHERE account_key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return accountState{}, nil
	}
	if err != nil {
		return accountState{}, err
	}
	var state accountState
	err = json.Unmarshal(raw, &state)
	return state, err
}

func (s *Sync) save(ctx context.Context, key string, state accountState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sub2api_state (account_key, state) VALUES (?, ?)
		ON CONFLICT (account_key) DO UPDATE SET state = excluded.state`, key, string(raw))
	return err
}

// ImportLegacy carries over pending resets before the worker starts and leaves
// newer state in place when a migration is repeated.
func (s *Sync) ImportLegacy(ctx context.Context, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() > 8<<20 {
		return errors.New("旧 Sub2API 状态文件过大")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var records map[string]legacyState
	if json.Unmarshal(raw, &records) != nil || records == nil {
		return errors.New("旧 Sub2API 状态文件格式无效")
	}
	transaction, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for key, legacy := range records {
		lastSlash := strings.LastIndex(key, "/")
		if lastSlash < 0 {
			return errors.New("旧 Sub2API 账号状态地址无效")
		}
		id, idErr := strconv.ParseInt(key[lastSlash+1:], 10, 64)
		api, err := newClient(key[:lastSlash], "import")
		if err != nil || idErr != nil || id <= 0 {
			return errors.New("旧 Sub2API 账号状态地址无效")
		}
		state, err := legacy.convert()
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(state)
		if err != nil {
			return err
		}
		if _, err := transaction.ExecContext(ctx, `INSERT INTO sub2api_state (account_key, state) VALUES (?, ?)
			ON CONFLICT (account_key) DO NOTHING`, api.base.String()+"/"+strconv.FormatInt(id, 10), string(encoded)); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

type legacyState struct {
	Schedule        []json.RawMessage `json:"schedule"`
	CycleStart      float64           `json:"cycle_start"`
	OpeningUsage    string            `json:"opening_usage_usd"`
	LedgerSince     float64           `json:"ledger_since"`
	CalibrationDue  float64           `json:"calibration_due"`
	LastCalibration float64           `json:"last_calibration"`
	LastReset       float64           `json:"last_reset"`
	LimitUSD        string            `json:"limit_usd"`
	Signature       []json.RawMessage `json:"quota_settings"`
	Calibration     *struct {
		Target    string            `json:"target"`
		Due       float64           `json:"due"`
		Signature []json.RawMessage `json:"quota_settings"`
	} `json:"calibration"`
	Reset *struct {
		Target     string            `json:"target"`
		CycleStart float64           `json:"cycle_start"`
		Sent       map[string]string `json:"sent"`
		Accepted   bool              `json:"accepted"`
	} `json:"reset"`
}

func (old legacyState) convert() (accountState, error) {
	state := accountState{
		CycleStart: int64(old.CycleStart), OpeningUsage: old.OpeningUsage, LedgerSince: old.LedgerSince,
		CalibrationDue: int64(old.CalibrationDue), LastCalibration: old.LastCalibration, LastReset: old.LastReset,
		LimitUSD: old.LimitUSD, Signature: legacySignature(old.Signature),
	}
	if len(old.Schedule) == 3 {
		if json.Unmarshal(old.Schedule[0], &state.Location) != nil || json.Unmarshal(old.Schedule[1], &state.ResetDay) != nil ||
			json.Unmarshal(old.Schedule[2], &state.ResetTime) != nil {
			return accountState{}, errors.New("旧 Sub2API 周期格式无效")
		}
	}
	if old.Calibration != nil {
		state.Calibration = &calibrationIntent{Target: old.Calibration.Target, Due: int64(old.Calibration.Due), Signature: legacySignature(old.Calibration.Signature)}
	}
	if old.Reset != nil {
		if _, err := decimalAmount(old.Reset.Target); err != nil {
			return accountState{}, fmt.Errorf("旧 Sub2API 重置目标格式无效: %w", err)
		}
		state.Reset = &resetIntent{Target: old.Reset.Target, CycleStart: int64(old.Reset.CycleStart), Sent: old.Reset.Sent, Accepted: old.Reset.Accepted}
	}
	return state, nil
}

func legacySignature(values []json.RawMessage) signature {
	if len(values) != 3 {
		return signature{}
	}
	result := signature{MonthlyYuan: string(values[0]), USDCNY: string(values[1])}
	_ = json.Unmarshal(values[2], &result.CalibrateAt)
	return result
}
