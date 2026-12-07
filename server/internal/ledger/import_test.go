package ledger

import (
	"bytes"
	"compress/zlib"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLegacyImportSnapshotsWALAndKeepsCumulative(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	source := filepath.Join(root, "old ledger #1.db")
	old, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	old.SetMaxOpenConns(1)
	if _, err := old.Exec(`PRAGMA journal_mode=WAL;
		PRAGMA wal_autocheckpoint=0;
		CREATE TABLE requests (id INTEGER PRIMARY KEY AUTOINCREMENT, request_id TEXT UNIQUE, ts REAL, model TEXT,
			stream INTEGER, status TEXT, input_tokens INTEGER, output_tokens INTEGER, peak INTEGER, credits REAL, yuan TEXT);
		CREATE TABLE request_details (request_id TEXT PRIMARY KEY, client_ip TEXT, request_json TEXT, response_json TEXT);
		CREATE TABLE request_totals (id INTEGER PRIMARY KEY, n INTEGER, credits REAL);
		INSERT INTO request_totals VALUES (1, 3, 123);`); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if _, err := old.Exec(`INSERT INTO requests(request_id,ts,model,stream,status,input_tokens,output_tokens,peak,credits,yuan)
		VALUES ('one',?,'model-a',1,'completed',1000,200,1,1.08,NULL), ('two',?,'model-a',0,'failed',1000,200,0,NULL,'0.0054')`,
		float64(start.Unix())+0.125, start.Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	_, _ = z.Write([]byte(`{"http_status":200,"usage_reported":true,"headers":[["Cookie","secret"]],"sse":{"text":"data: hello\n\n","truncated":true}}`))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO request_details VALUES ('one','127.0.0.1',?,?), ('two','','null','null')`,
		`{"body":{"large_integer":9223372036854775807},"headers":[["Authorization","secret"],["X-Private_Key","secret"]],"truncated":true}`, compressed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(source + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("fixture has no live WAL: %v", err)
	}
	preview, err := (*Store)(nil).ImportLegacy(ctx, source, start, end, true)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Imported != 0 || preview.Records != 2 || preview.TotalRecords != 3 || preview.TotalYuan.String() != "1.23" ||
		preview.CycleYuan.String() != "0.0162" || preview.PeakYuan.String() != "0.0108" || preview.OffpeakYuan.String() != "0.0054" ||
		preview.ModelYuan["model-a"].String() != "0.0108" || len(preview.Models) != 1 {
		t.Fatalf("preview: %+v", preview)
	}
	destination, err := Open(ctx, filepath.Join(root, "new.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer destination.DB.Close()
	imported, err := destination.ImportLegacy(ctx, source, start, end, false)
	if err != nil || imported.Imported != 2 {
		t.Fatalf("first import: %+v, %v", imported, err)
	}
	var summary, detail []byte
	if err := destination.DB.QueryRow(`SELECT summary,detail FROM requests WHERE request_id='one'`).Scan(&summary, &detail); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(summary, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["http_status"] != float64(200) || fields["first_token_ms"] != nil || fields["cached_tokens"] != nil || fields["yuan"] != "0.0108" {
		t.Fatalf("summary fields: %s", summary)
	}
	parts, err := decodeDetail(detail)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(parts)
	if bytes.Contains(encoded, []byte("secret")) || !bytes.Contains(encoded, []byte(`"sse_truncated":true`)) || !bytes.Contains(encoded, []byte(`"truncated":true`)) {
		t.Fatalf("detail: %s", encoded)
	}
	var state string
	if err := destination.DB.QueryRow(`SELECT detail_state FROM requests WHERE request_id='two'`).Scan(&state); err != nil || state != "summary_only" {
		t.Fatalf("summary-only state: %q, %v", state, err)
	}
	assertTotals := func(wantCount int, wantAmount string) {
		t.Helper()
		var count int
		var amount string
		if err := destination.DB.QueryRow(`SELECT n,yuan FROM totals WHERE id=1`).Scan(&count, &amount); err != nil || count != wantCount || amount != wantAmount {
			t.Fatalf("totals: %d, %q, %v", count, amount, err)
		}
	}
	assertTotals(3, "1.23")
	repeat, err := destination.ImportLegacy(ctx, source, start, end, false)
	if err != nil || !repeat.Repeated || repeat.Imported != 0 {
		t.Fatalf("repeated import: %+v, %v", repeat, err)
	}
	assertTotals(3, "1.23")
	if _, err := old.Exec(`DELETE FROM requests WHERE request_id='one';
		INSERT INTO requests (request_id,ts,model,status,credits) VALUES ('three',?,'model-b','completed',200);
		UPDATE request_totals SET n=4,credits=323 WHERE id=1;`, start.Add(2*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	updated, err := destination.ImportLegacy(ctx, source, start, end, false)
	if err != nil || updated.Imported != 1 || updated.Repeated {
		t.Fatalf("updated snapshot: %+v, %v", updated, err)
	}
	assertTotals(4, "3.23")
}
