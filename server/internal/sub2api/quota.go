package sub2api

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"time"
)

func (s *Sync) calibrate(ctx context.Context, api client, row account, key string, state accountState, cycle Cycle, now time.Time,
	due int64, currentSignature signature, monthly, rate *big.Rat) (accountState, account, error) {
	operation := state.Calibration
	if operation == nil || operation.Signature != currentSignature {
		opening, err := decimalAmount(state.OpeningUsage)
		if err != nil {
			return state, row, err
		}
		ledgerSince := fromUnixSeconds(state.LedgerSince)
		if ledgerSince.Before(cycle.Start) {
			ledgerSince = cycle.Start
		}
		end := now
		if end.After(cycle.End) {
			end = cycle.End
		}
		spent := new(big.Rat)
		if ledgerSince.Before(end) {
			spentText, err := s.spend(ctx, ledgerSince, end)
			if err != nil {
				return state, row, err
			}
			spent, err = decimalAmount(spentText)
			if err != nil {
				return state, row, err
			}
		}
		usedText, err := row.value("quota_used")
		if err != nil {
			return state, row, err
		}
		used, _ := decimalAmount(usedText)
		consumed := new(big.Rat).Add(opening, spent.Quo(spent, rate))
		remaining := new(big.Rat).Quo(monthly, rate)
		remaining.Sub(remaining, consumed)
		if remaining.Sign() > 0 {
			used.Add(used, remaining)
		}
		operation = &calibrationIntent{Target: nativeLimit(used), Due: due, Signature: currentSignature}
		state.Calibration = operation
		if err := s.save(ctx, key, state); err != nil {
			return state, row, err
		}
	}
	row, err := ensureLimit(ctx, api, row, operation.Target)
	if err != nil {
		return state, row, err
	}
	state.Calibration, state.CalibrationDue, state.LastCalibration = nil, operation.Due, unixSeconds(now)
	state.LimitUSD, state.Signature = operation.Target, operation.Signature
	return state, row, s.save(ctx, key, state)
}

func (s *Sync) rollover(ctx context.Context, api client, row account, key string, state accountState, now time.Time) (accountState, account, error) {
	operation := *state.Reset
	if now.Unix() < operation.CycleStart {
		return state, row, errors.New("网关时钟早于待处理的月度周期，等待时钟恢复")
	}
	row, err := ensureLimit(ctx, api, row, operation.Target)
	if err != nil {
		return state, row, err
	}
	counters, hasUsage, err := row.counters()
	if err != nil {
		return state, row, err
	}
	switch {
	case operation.Accepted:
	case operation.Sent != nil:
		used, _ := decimalAmount(counters["quota_used"])
		before, err := decimalAmount(operation.Sent["quota_used"])
		if err != nil {
			return state, row, err
		}
		if hasUsage && used.Cmp(before) >= 0 {
			return state, row, errors.New("月度重置结果待确认，请在 Sub2API 核对该账号的原生用量")
		}
	case hasUsage:
		// Persist before the HTTP call. A process exit here leaves a record that
		// must be resolved through readback before another reset is considered.
		operation.Sent = counters
		state.Reset = &operation
		if err := s.save(ctx, key, state); err != nil {
			return state, row, err
		}
		if err := api.reset(ctx, row.ID); err != nil {
			var responseStatus statusError
			rejected := errors.As(err, &responseStatus) && responseStatus >= 400 && responseStatus < 500 && responseStatus != http.StatusRequestTimeout
			if errors.Is(err, errUnsent) || rejected {
				retry := operation
				retry.Sent = nil
				state.Reset = &retry
				if saveErr := s.save(ctx, key, state); saveErr != nil {
					state.Reset = &operation
					return state, row, errors.Join(err, saveErr)
				}
			}
			return state, row, err
		}
		operation.Accepted = true
		if err := s.save(ctx, key, state); err != nil {
			return state, row, err
		}
		row, err = api.account(ctx, row.ID)
		if err == nil {
			row, err = ensureLimit(ctx, api, row, operation.Target)
		}
		if err != nil {
			return state, row, err
		}
	}
	state.Reset, state.LastReset, state.LimitUSD = nil, unixSeconds(now), operation.Target
	state.CycleStart, state.OpeningUsage, state.LedgerSince = operation.CycleStart, "0", float64(operation.CycleStart)
	state.Calibration, state.CalibrationDue = nil, 0
	return state, row, s.save(ctx, key, state)
}

func (s *Sync) confirmReset(ctx context.Context, settings Settings, expectedCycle int64, checkRevision func(Settings) error) error {
	key := settings.accountKey()
	state, err := s.load(ctx, key)
	if err != nil {
		return err
	}
	if state.Reset == nil || state.Reset.CycleStart != expectedCycle || state.Reset.Sent == nil || state.Reset.Accepted {
		return errors.New("当前没有与之匹配的待确认重置")
	}
	if err := checkRevision(settings); err != nil {
		return err
	}
	state.Reset.Accepted = true
	if err := s.save(ctx, key, state); err != nil {
		return err
	}
	s.notify()
	return nil
}

func ensureLimit(ctx context.Context, api client, row account, target string) (account, error) {
	targetAmount, err := decimalAmount(target)
	if err != nil {
		return row, err
	}
	limit, err := row.value("quota_limit")
	if err != nil {
		return row, err
	}
	actual, _ := decimalAmount(limit)
	if actual.Cmp(targetAmount) == 0 {
		return row, nil
	}
	if err := api.setLimit(ctx, row.ID, target); err != nil {
		return row, err
	}
	row, err = api.account(ctx, row.ID)
	if err != nil {
		return row, err
	}
	limit, err = row.value("quota_limit")
	if err != nil {
		return row, err
	}
	actual, _ = decimalAmount(limit)
	if actual.Cmp(targetAmount) != 0 {
		return row, errors.New("Sub2API 额度更新未通过回读验证")
	}
	return row, nil
}

func (row account) counters() (map[string]string, bool, error) {
	counters := make(map[string]string, 3)
	hasUsage := false
	for _, name := range []string{"quota_used", "quota_daily_used", "quota_weekly_used"} {
		value, err := row.value(name)
		if err != nil {
			return nil, false, err
		}
		counters[name] = value
		valueAmount, _ := decimalAmount(value)
		hasUsage = hasUsage || valueAmount.Sign() > 0
	}
	return counters, hasUsage, nil
}
