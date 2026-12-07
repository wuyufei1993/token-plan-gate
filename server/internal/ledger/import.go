package ledger

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"modernc.org/sqlite"
)

type LegacyImportReport struct {
	Version      int                        `json:"version"`
	Source       string                     `json:"source"`
	Records      int64                      `json:"records"`
	First        *time.Time                 `json:"first,omitempty"`
	Last         *time.Time                 `json:"last,omitempty"`
	RetainedYuan decimal.Decimal            `json:"retained_yuan"`
	TotalRecords int64                      `json:"total_records"`
	TotalYuan    decimal.Decimal            `json:"total_yuan"`
	CycleYuan    decimal.Decimal            `json:"cycle_yuan"`
	PeakYuan     decimal.Decimal            `json:"peak_yuan"`
	OffpeakYuan  decimal.Decimal            `json:"offpeak_yuan"`
	ModelYuan    map[string]decimal.Decimal `json:"model_yuan"`
	Models       []string                   `json:"models"`
	Imported     int64                      `json:"imported"`
	Repeated     bool                       `json:"repeated"`
}

const legacyImportVersion = 1

type legacySnapshot struct {
	report      LegacyImportReport
	query       string
	maxID       int64
	fingerprint string
}

// ImportLegacy snapshots a Python ledger before reading it. Preview leaves the
// destination untouched. Import and its progress marker commit together.
func (s *Store) ImportLegacy(ctx context.Context, source string, start, end time.Time, preview bool) (LegacyImportReport, error) {
	if !start.Before(end) {
		return LegacyImportReport{}, errors.New("导入周期区间无效")
	}
	path, err := filepath.Abs(source)
	if err != nil {
		return LegacyImportReport{}, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return LegacyImportReport{}, err
	}
	if !preview {
		if s == nil || s.DB == nil {
			return LegacyImportReport{}, errors.New("导入需要目标账本")
		}
		if err := checkLegacyDestination(ctx, s.DB, path); err != nil {
			return LegacyImportReport{}, err
		}
	}
	dir, err := os.MkdirTemp("", "tokenplangate-import-")
	if err != nil {
		return LegacyImportReport{}, err
	}
	defer os.RemoveAll(dir)
	backup := filepath.Join(dir, "legacy.db")
	if err := backupLegacy(ctx, path, backup); err != nil {
		return LegacyImportReport{}, fmt.Errorf("备份旧账本: %w", err)
	}
	old, err := sql.Open("sqlite", readOnlySQLite(backup))
	if err != nil {
		return LegacyImportReport{}, err
	}
	defer old.Close()
	snapshot, err := inspectLegacy(ctx, old, path, start, end)
	if err != nil || preview {
		return snapshot.report, err
	}
	return s.applyLegacy(ctx, old, snapshot)
}

func readOnlySQLite(path string) string {
	path = filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String()
}

func backupLegacy(ctx context.Context, source, destination string) error {
	db, err := sql.Open("sqlite", readOnlySQLite(source))
	if err != nil {
		return err
	}
	defer db.Close()
	connection, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	return connection.Raw(func(driver any) (err error) {
		backup, err := driver.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		}).NewBackup(destination)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, backup.Finish()) }()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := backup.Step(256)
			if err != nil || !more {
				return err
			}
		}
	})
}

func checkLegacyDestination(ctx context.Context, db *sql.DB, source string) error {
	var seq int
	var name, path string
	if err := db.QueryRowContext(ctx, `PRAGMA database_list`).Scan(&seq, &name, &path); err != nil {
		return err
	}
	if path == "" {
		return nil
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	destinationInfo, err := os.Stat(path)
	if err != nil {
		return err
	}
	if os.SameFile(sourceInfo, destinationInfo) {
		return errors.New("旧账本和目标账本须使用不同文件")
	}
	return nil
}

type legacyColumns map[string]bool

func tableColumns(ctx context.Context, db *sql.DB, table string) (legacyColumns, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := legacyColumns{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}

func (columns legacyColumns) field(alias, name string) string {
	if columns[name] {
		return alias + `."` + name + `"`
	}
	return "NULL"
}

func legacyRequestQuery(requests, detail legacyColumns, withPayload bool) string {
	columns := []string{"r.rowid", "r.request_id", "r.ts"}
	if requests["id"] {
		columns[0] = "r.id"
	}
	for _, name := range []string{"model", "requested_model", "protocol", "stream", "status", "input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens", "total_tokens", "peak", "multiplier", "error"} {
		columns = append(columns, requests.field("r", name))
	}
	for _, prefix := range []string{"", "input_", "output_", "cache_"} {
		columns = append(columns, requests.field("r", prefix+"yuan"), requests.field("r", prefix+"credits"))
	}
	for _, name := range []string{"client_ip", "http_status", "duration_ms", "first_token_ms"} {
		columns = append(columns, "COALESCE("+detail.field("d", name)+", "+requests.field("r", name)+")")
	}
	columns = append(columns, detail.field("d", "request_id"))
	if withPayload {
		columns = append(columns, detail.field("d", "request_json"), detail.field("d", "response_json"))
	} else {
		columns = append(columns, "NULL", "NULL")
	}
	query := "SELECT " + strings.Join(columns, ",") + " FROM requests r"
	if detail["request_id"] {
		query += " LEFT JOIN request_details d ON d.request_id = r.request_id"
	}
	return query + " ORDER BY " + columns[0]
}

func inspectLegacy(ctx context.Context, db *sql.DB, source string, start, end time.Time) (legacySnapshot, error) {
	snapshot := legacySnapshot{report: LegacyImportReport{
		Version: legacyImportVersion, Source: source, ModelYuan: map[string]decimal.Decimal{}, Models: []string{},
	}}
	requests, err := tableColumns(ctx, db, "requests")
	if err != nil {
		return snapshot, err
	}
	if !requests["request_id"] || !requests["ts"] {
		return snapshot, errors.New("旧账本请求表缺少 ID 或时间")
	}
	details, err := tableColumns(ctx, db, "request_details")
	if err != nil {
		return snapshot, err
	}
	if !details["request_id"] {
		details = nil
	}
	snapshot.query = legacyRequestQuery(requests, details, true)
	rows, err := db.QueryContext(ctx, legacyRequestQuery(requests, details, false))
	if err != nil {
		return snapshot, err
	}
	defer rows.Close()
	digest := sha256.New()
	report := &snapshot.report
	for rows.Next() {
		row, err := scanLegacy(rows)
		if err != nil {
			return snapshot, err
		}
		snapshot.maxID = row.ID
		report.Records++
		amount := row.Prices[0].value
		report.RetainedYuan = report.RetainedYuan.Add(amount)
		moment := row.Moment.In(start.Location())
		if report.First == nil || moment.Before(*report.First) {
			report.First = &moment
		}
		if report.Last == nil || moment.After(*report.Last) {
			report.Last = &moment
		}
		if _, found := report.ModelYuan[row.Model.String]; !found && row.Model.String != "" {
			report.Models = append(report.Models, row.Model.String)
			report.ModelYuan[row.Model.String] = decimal.Zero
		}
		if !moment.Before(start) && moment.Before(end) {
			report.CycleYuan = report.CycleYuan.Add(amount)
			if row.Peak.Bool {
				report.PeakYuan = report.PeakYuan.Add(amount)
			} else {
				report.OffpeakYuan = report.OffpeakYuan.Add(amount)
			}
			if row.Status.String == "completed" && row.Model.String != "" {
				report.ModelYuan[row.Model.String] = report.ModelYuan[row.Model.String].Add(amount)
			}
		}
		fmt.Fprintf(digest, "%d:%q:%s\n", row.ID, row.RequestID, amount)
	}
	if err := rows.Err(); err != nil {
		return snapshot, err
	}
	sort.Strings(report.Models)
	report.TotalRecords, report.TotalYuan, err = legacyTotals(ctx, db, *report)
	if err != nil {
		return snapshot, err
	}
	fmt.Fprintf(digest, "%d:%s", report.TotalRecords, report.TotalYuan)
	snapshot.fingerprint = fmt.Sprintf("%x", digest.Sum(nil))
	return snapshot, nil
}

func legacyTotals(ctx context.Context, db *sql.DB, report LegacyImportReport) (int64, decimal.Decimal, error) {
	columns, err := tableColumns(ctx, db, "request_totals")
	if err != nil {
		return 0, decimal.Zero, err
	}
	if !columns["n"] {
		return report.Records, report.RetainedYuan, nil
	}
	var count int64
	var yuan, credits any
	err = db.QueryRowContext(ctx, "SELECT t.n,"+columns.field("t", "yuan")+","+columns.field("t", "credits")+" FROM request_totals t LIMIT 1").Scan(&count, &yuan, &credits)
	if errors.Is(err, sql.ErrNoRows) {
		return report.Records, report.RetainedYuan, nil
	}
	if err != nil {
		return 0, decimal.Zero, err
	}
	amount, err := legacyPrice(yuan, credits)
	if err != nil {
		return 0, decimal.Zero, err
	}
	if count < report.Records || !amount.valid {
		return 0, decimal.Zero, errors.New("旧账本累计记录与现存数据不一致")
	}
	return count, amount.value, nil
}

type legacyAmount struct {
	value decimal.Decimal
	valid bool
}

func legacyPrice(yuan, credits any) (legacyAmount, error) {
	shift := int32(0)
	if yuan == nil {
		yuan, shift = credits, -2
	}
	var result decimal.Decimal
	var err error
	switch value := yuan.(type) {
	case nil:
		return legacyAmount{}, nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return legacyAmount{}, errors.New("旧账本包含无效金额")
		}
		result = decimal.NewFromFloat(value)
	case int64:
		result = decimal.NewFromInt(value)
	case []byte:
		result, err = decimal.NewFromString(string(value))
	case string:
		result, err = decimal.NewFromString(value)
	default:
		err = errors.New("旧账本包含无效金额")
	}
	return legacyAmount{value: result.Shift(shift), valid: err == nil}, err
}

type legacyRequest struct {
	ID             int64
	RequestID      string
	Moment         time.Time
	Model          sql.NullString
	RequestedModel sql.NullString
	Protocol       sql.NullString
	Stream         sql.NullBool
	Status         sql.NullString
	Tokens         [5]sql.NullInt64
	Peak           sql.NullBool
	Multiplier     sql.NullFloat64
	Error          sql.NullString
	Prices         [4]legacyAmount
	IP             sql.NullString
	HTTP           sql.NullInt64
	Duration       sql.NullInt64
	FirstToken     sql.NullInt64
	DetailID       sql.NullString
	Request        []byte
	Response       []byte
}

func scanLegacy(rows *sql.Rows) (legacyRequest, error) {
	var row legacyRequest
	var seconds float64
	var prices [8]any
	err := rows.Scan(&row.ID, &row.RequestID, &seconds, &row.Model, &row.RequestedModel, &row.Protocol, &row.Stream, &row.Status,
		&row.Tokens[0], &row.Tokens[1], &row.Tokens[2], &row.Tokens[3], &row.Tokens[4], &row.Peak, &row.Multiplier, &row.Error,
		&prices[0], &prices[1], &prices[2], &prices[3], &prices[4], &prices[5], &prices[6], &prices[7],
		&row.IP, &row.HTTP, &row.Duration, &row.FirstToken, &row.DetailID, &row.Request, &row.Response)
	if err != nil {
		return row, err
	}
	if row.RequestID == "" || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < -62135596800 || seconds >= 253402300800 {
		return row, errors.New("旧账本存在无效请求 ID 或时间")
	}
	row.Moment = time.UnixMicro(int64(math.Round(seconds * 1e6)))
	for i := range row.Prices {
		if row.Prices[i], err = legacyPrice(prices[i*2], prices[i*2+1]); err != nil {
			return row, err
		}
	}
	return row, nil
}

func (row legacyRequest) summary(response map[string]any) map[string]any {
	summary := map[string]any{
		"request_id": row.RequestID, "ts": timestamp(row.Moment), "time": label(row.Moment),
		"model": optional(row.Model.String, row.Model.Valid), "requested_model": optional(row.RequestedModel.String, row.RequestedModel.Valid),
		"protocol": optional(row.Protocol.String, row.Protocol.Valid), "status": optional(row.Status.String, row.Status.Valid),
		"stream": optional(row.Stream.Bool, row.Stream.Valid), "peak": optional(row.Peak.Bool, row.Peak.Valid),
		"error": optional(row.Error.String, row.Error.Valid), "multiplier": optional(row.Multiplier.Float64, row.Multiplier.Valid),
		"client_ip": optional(row.IP.String, row.IP.Valid), "duration_ms": optional(row.Duration.Int64, row.Duration.Valid),
		"first_token_ms": optional(row.FirstToken.Int64, row.FirstToken.Valid), "http_status": optional(row.HTTP.Int64, row.HTTP.Valid),
	}
	if !row.HTTP.Valid {
		summary["http_status"] = response["http_status"]
	}
	if reported, ok := response["usage_reported"].(bool); ok {
		summary["usage_reported"] = reported
	}
	for i, name := range []string{"input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens", "total_tokens"} {
		summary[name] = optional(row.Tokens[i].Int64, row.Tokens[i].Valid)
	}
	for i, prefix := range []string{"", "input_", "output_", "cache_"} {
		summary[prefix+"yuan"] = optional(row.Prices[i].value, row.Prices[i].valid)
		summary[prefix+"credits"] = optional(row.Prices[i].value.Shift(2), row.Prices[i].valid)
	}
	return summary
}

func optional[T any](v T, valid bool) any {
	if !valid {
		return nil
	}
	return v
}

func legacyDetail(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if !json.Valid(raw) {
		reader, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		const maxPart = 32 << 20
		raw, err = io.ReadAll(io.LimitReader(reader, maxPart+1))
		if err != nil || len(raw) > maxPart {
			return nil, errors.New("旧账本正文无法解压或超过迁移上限")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var detail map[string]any
	if err := decoder.Decode(&detail); err != nil {
		return nil, err
	}
	switch headers := detail["headers"].(type) {
	case []any:
		for _, item := range headers {
			pair, _ := item.([]any)
			if len(pair) == 2 && legacySensitive(fmt.Sprint(pair[0])) {
				pair[1] = "[REDACTED]"
			}
		}
	case map[string]any:
		for key := range headers {
			if legacySensitive(key) {
				headers[key] = "[REDACTED]"
			}
		}
	}
	return detail, nil
}

func legacySensitive(name string) bool {
	if sensitive(name) {
		return true
	}
	parts := strings.FieldsFunc(strings.ToLower(name), func(char rune) bool { return char == '-' || char == '_' })
	for _, part := range parts {
		switch part {
		case "cookie2", "password", "credential", "key", "apikey":
			return true
		}
	}
	return false
}

const legacyImportSchema = `CREATE TABLE IF NOT EXISTS legacy_imports (
	source TEXT PRIMARY KEY,
	version INTEGER NOT NULL,
	fingerprint TEXT NOT NULL,
	max_id INTEGER NOT NULL,
	total_records INTEGER NOT NULL,
	total_yuan TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS legacy_imports_fingerprint ON legacy_imports(fingerprint);`

func (s *Store) applyLegacy(ctx context.Context, old *sql.DB, snapshot legacySnapshot) (LegacyImportReport, error) {
	report := snapshot.report
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, legacyImportSchema); err != nil {
		return report, err
	}
	deltaCount, deltaAmount := report.TotalRecords, report.TotalYuan
	var previousVersion, previousMaxID, previousRecords int64
	var previousFingerprint, previousAmountText string
	err = tx.QueryRowContext(ctx, `SELECT version, fingerprint, max_id, total_records, total_yuan FROM legacy_imports
		WHERE source = ? OR fingerprint = ? ORDER BY source = ? DESC LIMIT 1`, report.Source, snapshot.fingerprint, report.Source).
		Scan(&previousVersion, &previousFingerprint, &previousMaxID, &previousRecords, &previousAmountText)
	if err == nil {
		if previousVersion != legacyImportVersion {
			return report, errors.New("旧账本已有不兼容的导入记录")
		}
		previousAmount, err := decimal.NewFromString(previousAmountText)
		if err != nil {
			return report, err
		}
		if previousRecords > report.TotalRecords {
			return report, errors.New("旧账本累计数早于上次导入")
		}
		deltaCount = report.TotalRecords - previousRecords
		deltaAmount = report.TotalYuan.Sub(previousAmount)
		report.Repeated = previousFingerprint == snapshot.fingerprint
	} else if !errors.Is(err, sql.ErrNoRows) {
		return report, err
	}
	if !report.Repeated {
		overlapCount, overlapAmount, err := importLegacyRows(ctx, tx, old, snapshot.query, previousMaxID, &report)
		if err != nil {
			return report, err
		}
		if report.Imported+overlapCount > deltaCount {
			return report, errors.New("导入请求数超出旧账本累计增量")
		}
		deltaCount -= overlapCount
		deltaAmount = deltaAmount.Sub(overlapAmount)
		var currentTotals string
		if err := tx.QueryRowContext(ctx, `SELECT yuan FROM totals WHERE id = 1`).Scan(&currentTotals); err != nil {
			return report, err
		}
		currentAmount, err := decimal.NewFromString(currentTotals)
		if err != nil {
			return report, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE totals SET n = n + ?, yuan = ? WHERE id = 1`, deltaCount, currentAmount.Add(deltaAmount).String()); err != nil {
			return report, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO legacy_imports(source, version, fingerprint, max_id, total_records, total_yuan)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(source) DO UPDATE SET fingerprint = excluded.fingerprint, max_id = excluded.max_id,
			total_records = excluded.total_records, total_yuan = excluded.total_yuan`,
		report.Source, legacyImportVersion, snapshot.fingerprint, max(snapshot.maxID, previousMaxID), report.TotalRecords, report.TotalYuan.String())
	if err != nil {
		return report, err
	}
	return report, tx.Commit()
}

func importLegacyRows(ctx context.Context, tx *sql.Tx, old *sql.DB, query string, previousMaxID int64, report *LegacyImportReport) (int64, decimal.Decimal, error) {
	var overlapCount int64
	overlapAmount := decimal.Zero
	rows, err := old.QueryContext(ctx, query)
	if err != nil {
		return 0, decimal.Zero, err
	}
	defer rows.Close()
	for rows.Next() {
		row, err := scanLegacy(rows)
		if err != nil {
			return 0, decimal.Zero, err
		}
		if row.ID <= previousMaxID {
			continue
		}
		inserted, err := insertLegacyRequest(ctx, tx, row)
		if err != nil {
			return 0, decimal.Zero, err
		}
		if inserted {
			report.Imported++
		} else {
			overlapCount++
			overlapAmount = overlapAmount.Add(row.Prices[0].value)
		}
	}
	return overlapCount, overlapAmount, rows.Err()
}

func insertLegacyRequest(ctx context.Context, tx *sql.Tx, row legacyRequest) (bool, error) {
	request, err := legacyDetail(row.Request)
	if err != nil {
		return false, fmt.Errorf("旧请求正文格式无效: %w", err)
	}
	response, err := legacyDetail(row.Response)
	if err != nil {
		return false, fmt.Errorf("旧响应正文格式无效: %w", err)
	}
	if sse, ok := response["sse"].(map[string]any); ok {
		response["sse"], response["sse_truncated"] = sse["text"], sse["truncated"]
	}
	var detail []byte
	state := "not_captured"
	if request != nil || response != nil {
		detail, err = encodeDetail(request, response)
		if err != nil {
			return false, err
		}
		state = "captured"
	} else if row.DetailID.Valid {
		// Old ledgers stored the same null payload for expired and disabled capture.
		state = "summary_only"
	}
	summary, err := json.Marshal(row.summary(response))
	if err != nil {
		return false, err
	}
	amount := row.Prices[0].value
	result, err := tx.ExecContext(ctx, `INSERT INTO requests(request_id,ts,model,status,client_ip,stream,yuan,peak,
		input_tokens,output_tokens,cached_tokens,summary,detail,detail_state)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(request_id) DO NOTHING`,
		row.RequestID, row.Moment.UnixMicro(), row.Model.String, row.Status.String, row.IP.String, row.Stream.Bool, amount.String(), row.Peak.Bool,
		row.Tokens[0], row.Tokens[1], row.Tokens[2], summary, detail, state)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed == 1 {
		return changed == 1, err
	}
	var existingTime int64
	var existingModel, existingStatus, existingAmount string
	if err := tx.QueryRowContext(ctx, `SELECT ts, model, status, yuan FROM requests WHERE request_id = ?`, row.RequestID).
		Scan(&existingTime, &existingModel, &existingStatus, &existingAmount); err != nil {
		return false, err
	}
	previous, err := decimal.NewFromString(existingAmount)
	if err != nil || !previous.Equal(amount) || existingTime != row.Moment.UnixMicro() || existingModel != row.Model.String || existingStatus != row.Status.String {
		return false, errors.New("目标账本存在相同请求 ID，但记录内容不同")
	}
	return false, nil
}
