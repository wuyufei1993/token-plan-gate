package ledger

import (
	"bytes"
	"compress/zlib"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite"

	"tokenplangate/contracts/sql"
	"tokenplangate/server/internal/inference"
)

type Retention struct {
	Days         int `json:"days"`
	MaxMiB       int `json:"max_mib"`
	CaptureKiB   int `json:"capture_kib"`
	MetadataDays int `json:"metadata_days"`
}

func (r Retention) Validate() error {
	if r.Days < 0 || r.Days > 3650 || r.MaxMiB < 0 || r.MaxMiB > 65536 || r.CaptureKiB < 0 || r.CaptureKiB > 4096 {
		return fmt.Errorf("正文保留天数、容量或单次采集上限超出范围")
	}
	if r.MetadataDays != 0 && (r.MetadataDays < 35 || r.MetadataDays > 3650) {
		return fmt.Errorf("元数据保留天数须为 0 或 35–3650")
	}
	return nil
}

func (r Retention) CaptureBytes() int {
	if r.Days == 0 || r.MaxMiB == 0 {
		return 0
	}
	return min(r.CaptureKiB*1024, r.MaxMiB*1024*1024)
}

type Store struct {
	DB *sql.DB
}

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, migrations.Server); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db}, nil
}

func timestamp(ts time.Time) float64 {
	return float64(ts.UnixMicro()) / 1_000_000
}

func label(ts time.Time) string {
	return ts.In(time.Local).Format(time.RFC3339)
}

func (s *Store) Record(ctx context.Context, r inference.Record, pricing *Pricing, capture int) error {
	summary := map[string]any{
		"request_id": r.ID, "ts": timestamp(r.EndedAt), "time": label(r.EndedAt),
		"requested_model": r.RequestedModel, "model": r.Model, "protocol": r.Protocol,
		"status": r.Status, "error": r.Error, "stream": r.Stream, "client_ip": r.ClientIP,
		"http_status": r.HTTPStatus, "duration_ms": r.DurationMS, "first_token_ms": r.FirstTokenMS,
	}
	var charge Charge
	var input, output, cached any
	for _, key := range []string{"input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens", "total_tokens", "peak", "multiplier", "input_credits", "output_credits", "cache_credits", "credits", "input_yuan", "output_yuan", "cache_yuan", "yuan"} {
		summary[key] = nil
	}
	if u := r.Usage; u != nil {
		input, output, cached = u.InputTokens, u.OutputTokens, u.CachedTokens
		summary["input_tokens"], summary["output_tokens"], summary["cached_tokens"] = input, output, cached
		summary["reasoning_tokens"], summary["total_tokens"] = u.ReasoningTokens, u.TotalTokens
		charge = pricing.Bill(r.Model, r.EndedAt, u.InputTokens, u.OutputTokens, u.CachedTokens)
		summary["peak"], summary["multiplier"] = charge.Peak, charge.Multiplier
		summary["input_yuan"], summary["output_yuan"], summary["cache_yuan"], summary["yuan"] = charge.Input, charge.Output, charge.Cache, charge.Total
		summary["input_credits"], summary["output_credits"], summary["cache_credits"], summary["credits"] = charge.Input.Shift(2), charge.Output.Shift(2), charge.Cache.Shift(2), charge.Total.Shift(2)
		summary["rates"] = charge
	}
	data, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var detail []byte
	state := "not_captured"
	if capture > 0 {
		request := map[string]any{"method": r.Method, "path": r.Path, "protocol": r.RequestProto, "headers": redact(r.RequestHeaders), "body": r.RequestBody, "truncated": r.RequestTruncated}
		response := map[string]any{"protocol": r.ResponseProto, "http_status": r.HTTPStatus, "headers": redact(r.ResponseHeaders), "body": r.ResponseBody, "truncated": r.ResponseTruncated, "sse": r.SSE, "sse_truncated": r.SSETruncated}
		limitPart(request, capture/2)
		limitPart(response, capture/2)
		detail, err = encodeDetail(request, response)
		if err != nil {
			return err
		}
		state = "captured"
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO requests(request_id,ts,model,status,client_ip,stream,yuan,peak,input_tokens,output_tokens,cached_tokens,summary,detail,detail_state)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(request_id) DO NOTHING`, r.ID, r.EndedAt.UnixMicro(), r.Model, r.Status, r.ClientIP, r.Stream, charge.Total.String(), charge.Peak, input, output, cached, data, detail, state)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	var old string
	if err := tx.QueryRowContext(ctx, `SELECT yuan FROM totals WHERE id=1`).Scan(&old); err != nil {
		return err
	}
	total, err := decimal.NewFromString(old)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE totals SET n=n+1,yuan=? WHERE id=1`, total.Add(charge.Total).String()); err != nil {
		return err
	}
	return tx.Commit()
}

func sensitive(name string) bool {
	for name := range strings.FieldsFuncSeq(strings.ToLower(name), func(r rune) bool { return r == '-' || r == '_' }) {
		switch name {
		case "authorization", "cookie", "cookie2", "token", "secret", "password", "credential", "key", "apikey":
			return true
		}
	}
	return false
}

func redact(headers http.Header) [][2]string {
	result := make([][2]string, 0, len(headers))
	for name, values := range headers {
		for _, value := range values {
			if sensitive(name) {
				value = "[REDACTED]"
			}
			result = append(result, [2]string{name, value})
		}
	}
	return result
}

func limitPart(part map[string]any, limit int) {
	data, _ := json.Marshal(part)
	if len(data) <= limit {
		return
	}
	part["body"] = nil
	part["truncated"] = true
	data, _ = json.Marshal(part)
	if len(data) <= limit {
		return
	}
	part["headers"] = nil
	data, _ = json.Marshal(part)
	if len(data) <= limit {
		return
	}
	if part["sse"] != nil {
		part["sse"], part["sse_truncated"] = nil, true
	}
}

func encodeDetail(request, response any) ([]byte, error) {
	var buffer bytes.Buffer
	writer, err := zlib.NewWriterLevel(&buffer, zlib.BestSpeed)
	if err != nil {
		return nil, err
	}
	if err = json.NewEncoder(writer).Encode(map[string]any{"request": request, "response": response}); err != nil {
		writer.Close()
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func decodeDetail(data []byte) (map[string]any, error) {
	reader, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, 32<<20))
	if err != nil {
		return nil, err
	}
	var detail map[string]any
	if err := json.Unmarshal(raw, &detail); err != nil {
		return nil, err
	}
	for _, name := range []string{"request", "response"} {
		part, _ := detail[name].(map[string]any)
		switch headers := part["headers"].(type) {
		case []any:
			for _, header := range headers {
				pair, _ := header.([]any)
				if len(pair) == 2 && sensitive(fmt.Sprint(pair[0])) {
					pair[1] = "[REDACTED]"
				}
			}
		case map[string]any:
			for key := range headers {
				if sensitive(key) {
					headers[key] = "[REDACTED]"
				}
			}
		}
	}
	return detail, nil
}

func (s *Store) Prune(ctx context.Context, policy Retention, now time.Time) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		expired, err := s.DB.ExecContext(ctx, `UPDATE requests SET detail=NULL,detail_state='pruned' WHERE id IN
(SELECT id FROM requests WHERE detail IS NOT NULL AND ts<? ORDER BY ts,id LIMIT 100)`,
			now.AddDate(0, 0, -policy.Days).UnixMicro())
		if err != nil {
			return err
		}
		n, err := expired.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			break
		}
	}
	var size int64
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(length(detail)),0) FROM requests`).Scan(&size); err != nil {
		return err
	}
	limit := int64(policy.MaxMiB) << 20
	if policy.CaptureBytes() == 0 {
		limit = 0
	}
	for size > limit {
		rows, err := s.DB.QueryContext(ctx, `SELECT id,length(detail) FROM requests WHERE detail IS NOT NULL ORDER BY ts,id LIMIT 100`)
		if err != nil {
			return err
		}
		ids := make([]any, 0, 100)
		for rows.Next() && size > limit {
			var id, length int64
			if err = rows.Scan(&id, &length); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
			size -= length
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		params := strings.Repeat("?,", len(ids)-1) + "?"
		if _, err := s.DB.ExecContext(ctx, `UPDATE requests SET detail=NULL,detail_state='pruned' WHERE id IN (`+params+`)`, ids...); err != nil {
			return err
		}
	}
	if policy.MetadataDays != 0 {
		cutoff := now.AddDate(0, 0, -policy.MetadataDays).UnixMicro()
		for {
			result, err := s.DB.ExecContext(ctx, `DELETE FROM requests WHERE id IN (SELECT id FROM requests WHERE ts<? ORDER BY ts,id LIMIT 100)`, cutoff)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
	}
	_, err := s.DB.ExecContext(ctx, `PRAGMA incremental_vacuum(128)`)
	return err
}
