package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type Aggregate struct {
	Day      string          `json:"day,omitempty"`
	Model    string          `json:"model,omitempty"`
	Requests int64           `json:"requests"`
	Yuan     decimal.Decimal `json:"yuan"`
	Input    int64           `json:"input_tokens"`
	Output   int64           `json:"output_tokens"`
	Cached   int64           `json:"cached_tokens"`
}

func scanSpend(rows *sql.Rows) (decimal.Decimal, error) {
	defer rows.Close()
	total := decimal.Zero
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return total, err
		}
		n, err := decimal.NewFromString(value)
		if err != nil {
			return total, err
		}
		total = total.Add(n)
	}
	return total, rows.Err()
}

func (s *Store) Spend(ctx context.Context, start, end time.Time) (string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT yuan FROM requests WHERE ts>=? AND ts<?`, start.UnixMicro(), end.UnixMicro())
	if err != nil {
		return "", err
	}
	total, err := scanSpend(rows)
	return total.String(), err
}

func (s *Store) Summary(ctx context.Context, budget Budget, now time.Time) (map[string]any, error) {
	start, end := budget.Cycle(now)
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var allCount int64
	var allYuan decimal.Decimal
	if err := tx.QueryRowContext(ctx, `SELECT n,yuan FROM totals WHERE id=1`).Scan(&allCount, &allYuan); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT ts,model,status,yuan,peak,COALESCE(input_tokens,0),COALESCE(output_tokens,0),COALESCE(cached_tokens,0)
 FROM requests WHERE ts>=? AND ts<? ORDER BY ts`, start.UnixMicro(), end.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byModel := map[string]*Aggregate{}
	byDay := map[string]*Aggregate{}
	var count int64
	consumed, peak := decimal.Zero, decimal.Zero
	balance := budget.Balance
	if balance != nil && (balance.AtUS < start.UnixMicro() || balance.AtUS > now.UnixMicro()) {
		balance = nil
	}
	balanceSpend := decimal.Zero
	accumulate := func(a *Aggregate, amount decimal.Decimal, input, output, cached int64) {
		a.Requests++
		a.Yuan = a.Yuan.Add(amount)
		a.Input += input
		a.Output += output
		a.Cached += cached
	}
	for rows.Next() {
		var ts, input, output, cached int64
		var model, status string
		var amount decimal.Decimal
		var isPeak bool
		if err := rows.Scan(&ts, &model, &status, &amount, &isPeak, &input, &output, &cached); err != nil {
			return nil, err
		}
		count++
		consumed = consumed.Add(amount)
		if balance != nil && ts >= balance.AtUS {
			balanceSpend = balanceSpend.Add(amount)
		}
		if isPeak {
			peak = peak.Add(amount)
		}
		day := time.UnixMicro(ts).In(time.Local).Format(time.DateOnly)
		if byDay[day] == nil {
			byDay[day] = &Aggregate{Day: day}
		}
		accumulate(byDay[day], amount, input, output, cached)
		if status == "completed" {
			if byModel[model] == nil {
				byModel[model] = &Aggregate{Model: model}
			}
			accumulate(byModel[model], amount, input, output, cached)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	days := make([]*Aggregate, 0, len(byDay))
	for _, item := range byDay {
		days = append(days, item)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Day < days[j].Day })
	models := make([]*Aggregate, 0, len(byModel))
	for _, item := range byModel {
		models = append(models, item)
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].Yuan.Equal(models[j].Yuan) {
			return models[i].Model < models[j].Model
		}
		return models[i].Yuan.GreaterThan(models[j].Yuan)
	})
	remaining := budget.Monthly.Sub(consumed)
	if balance != nil {
		remaining = balance.Yuan.Sub(balanceSpend)
	}
	percent := decimal.Zero
	if budget.Monthly.IsPositive() {
		percent = remaining.Shift(2).DivRound(budget.Monthly, 6)
	}
	return map[string]any{
		"now":         label(now),
		"cycle":       map[string]any{"start": label(start), "end": label(end), "start_ts": timestamp(start), "end_ts": timestamp(end), "reset_day": budget.ResetDay, "reset_time": budget.ResetTime, "timezone": time.Local.String()},
		"budget_yuan": budget.Monthly, "consumed_yuan": consumed, "remaining_yuan": remaining, "remaining_percent": percent,
		"peak_yuan": peak, "offpeak_yuan": consumed.Sub(peak), "request_count": count, "by_day": days, "by_model": models,
		"all_time": map[string]any{"consumed_yuan": allYuan, "request_count": allCount},
	}, nil
}

type point struct {
	Input   int64   `json:"input"`
	Output  int64   `json:"output"`
	Cached  int64   `json:"cached"`
	Rate    float64 `json:"cache_hit_rate"`
	TS      float64 `json:"ts"`
	EndTS   float64 `json:"end_ts"`
	Time    string  `json:"time"`
	EndTime string  `json:"end_time"`
}

func (s *Store) Trends(ctx context.Context, now time.Time) (map[string]any, error) {
	now = now.In(time.Local)
	midnight := localWall(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC))
	start := now.Add(-24 * time.Hour)
	rows, err := s.DB.QueryContext(ctx, `SELECT ts,yuan,status,COALESCE(input_tokens,0),COALESCE(output_tokens,0),COALESCE(cached_tokens,0)
 FROM requests WHERE ts>=? AND ts<?`, minTime(start, midnight).UnixMicro(), now.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bins := make([]point, 288)
	today := Aggregate{Day: now.Format(time.DateOnly)}
	var succeeded int
	for rows.Next() {
		var ts, input, output, cached int64
		var amount decimal.Decimal
		var status string
		if err := rows.Scan(&ts, &amount, &status, &input, &output, &cached); err != nil {
			return nil, err
		}
		if ts >= midnight.UnixMicro() {
			today.Yuan = today.Yuan.Add(amount)
			today.Requests++
			if status == "completed" {
				succeeded++
			}
		}
		if ts >= start.UnixMicro() {
			bin := &bins[(ts-start.UnixMicro())/(5*time.Minute).Microseconds()]
			bin.Input += input
			bin.Output += output
			bin.Cached += max(0, min(cached, input))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	aggregate := func(count, width int) []point {
		result := make([]point, count)
		first := len(bins) - count*width
		for i := range result {
			from := first + i*width
			begin := start.Add(time.Duration(from) * 5 * time.Minute)
			end := begin.Add(time.Duration(width) * 5 * time.Minute)
			p := &result[i]
			p.TS, p.EndTS, p.Time, p.EndTime = timestamp(begin), timestamp(end), label(begin), label(end)
			for _, b := range bins[from : from+width] {
				p.Input += b.Input
				p.Output += b.Output
				p.Cached += b.Cached
			}
			if p.Input > 0 {
				p.Rate = 100 * float64(p.Cached) / float64(p.Input)
			}
		}
		return result
	}
	return map[string]any{"today": map[string]any{"date": today.Day, "yuan": today.Yuan, "requests": today.Requests, "succeeded": succeeded},
		"hours": aggregate(24, 12), "windows": map[string]any{"24": aggregate(24, 12), "6": aggregate(24, 3), "1": aggregate(12, 1)}}, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

var ErrFilter = errors.New("请求流水筛选参数无效")

func (s *Store) Requests(ctx context.Context, q url.Values) (map[string]any, error) {
	limit, offset := 35, 0
	for name, dst := range map[string]*int{"limit": &limit, "offset": &offset} {
		if raw := q.Get(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || (name == "limit" && (n < 1 || n > 200)) {
				return nil, ErrFilter
			}
			*dst = n
		}
	}
	clauses, args := []string{"1=1"}, []any{}
	start, err := date(q.Get("start_date"))
	if err != nil {
		return nil, ErrFilter
	}
	end, err := date(q.Get("end_date"))
	if err != nil || (!start.IsZero() && !end.IsZero() && start.After(end)) {
		return nil, ErrFilter
	}
	add := func(clause string, value any) { clauses = append(clauses, clause); args = append(args, value) }
	if !start.IsZero() {
		add("ts>=?", localWall(start).UnixMicro())
	}
	if !end.IsZero() {
		add("ts<?", localWall(end.AddDate(0, 0, 1)).UnixMicro())
	}
	for _, name := range []string{"model", "client_ip"} {
		if value := q.Get(name); value != "" {
			add(name+"=?", value)
		}
	}
	switch q.Get("type") {
	case "normal":
		add("stream=?", 0)
	case "stream":
		add("stream=?", 1)
	case "":
	default:
		return nil, ErrFilter
	}
	switch q.Get("outcome") {
	case "success":
		add("status=?", "completed")
	case "failure":
		add("status<>?", "completed")
	case "":
	default:
		return nil, ErrFilter
	}
	filtered := len(args) > 0 || q.Get("cursor") != ""
	if raw := q.Get("cursor"); raw != "" {
		rawTS, rawID, ok := strings.Cut(raw, ":")
		ts, terr := decimal.NewFromString(rawTS)
		id, ierr := strconv.ParseInt(rawID, 10, 64)
		if !ok || terr != nil || ierr != nil || id <= 0 || ts.Abs().GreaterThan(decimal.NewFromInt(253402300799)) {
			return nil, ErrFilter
		}
		clauses = append(clauses, "(ts,id)<(?,?)")
		args = append(args, ts.Shift(6).Round(0).IntPart(), id)
	}
	where := strings.Join(clauses, " AND ")
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result := map[string]any{"timezone": time.Local.String()}
	if !filtered {
		var total int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM requests`).Scan(&total); err != nil {
			return nil, err
		}
		result["total"] = total
	} else {
		offset = 0
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,ts,summary,detail_state FROM requests WHERE `+where+` ORDER BY ts DESC,id DESC LIMIT ? OFFSET ?`, append(args, limit+1, offset)...)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, limit)
	var lastTS, lastID int64
	var cursor any
	for rows.Next() {
		var id, ts int64
		var data []byte
		var state string
		if err := rows.Scan(&id, &ts, &data, &state); err != nil {
			rows.Close()
			return nil, err
		}
		if len(items) == limit {
			cursor = fmt.Sprintf("%s:%d", decimal.New(lastTS, -6).String(), lastID)
			break
		}
		item, err := summaryItem(data, id, ts, state)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
		lastTS, lastID = ts, id
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	result["items"], result["next_cursor"] = items, cursor
	if q.Get("include_filters") == "1" {
		filters := map[string]any{}
		for _, field := range []string{"model", "client_ip"} {
			values, err := options(ctx, tx, field)
			if err != nil {
				return nil, err
			}
			name := "models"
			if field == "client_ip" {
				name = "client_ips"
			}
			filters[name] = values
		}
		var oldest sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT min(ts) FROM requests`).Scan(&oldest); err != nil {
			return nil, err
		}
		if oldest.Valid {
			filters["oldest"] = label(time.UnixMicro(oldest.Int64))
		}
		result["filters"], result["options"] = filters, filters
	}
	return result, nil
}

func date(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.DateOnly, value)
}

func options(ctx context.Context, tx *sql.Tx, field string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT `+field+` FROM requests WHERE `+field+`<>'' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func summaryItem(data []byte, id, ts int64, state string) (map[string]any, error) {
	item := map[string]any{}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	if err := decoder.Decode(&item); err != nil {
		return nil, err
	}
	item["id"], item["time"], item["detail_state"] = id, label(time.UnixMicro(ts)), state
	return item, nil
}

func (s *Store) Request(ctx context.Context, requestID string) (map[string]any, error) {
	var id, ts int64
	var data, detail []byte
	var state string
	if err := s.DB.QueryRowContext(ctx, `SELECT id,ts,summary,detail,detail_state FROM requests WHERE request_id=?`, requestID).Scan(&id, &ts, &data, &detail, &state); err != nil {
		return nil, err
	}
	item, err := summaryItem(data, id, ts, state)
	if err != nil {
		return nil, err
	}
	item["request"], item["response"] = nil, nil
	if len(detail) > 0 {
		payload, err := decodeDetail(detail)
		if err != nil {
			return nil, err
		}
		item["request"], item["response"] = payload["request"], payload["response"]
	}
	return item, nil
}
