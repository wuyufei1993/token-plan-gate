package ledger

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// 趋势图的时间刻度必须落在本地整点、整 15 分钟、整 5 分钟上。
// 旧实现按「当前时刻往前推 N 小时」切桶，刻度会漂移成 14:05 这类值。
func TestTrendsAlignsBucketsToLocalClock(t *testing.T) {
	zone := time.FixedZone("test-local", 8*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "trends.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	now := time.Date(2026, 12, 10, 14, 7, 39, 0, zone)

	trend, err := store.Trends(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, window := range []struct {
		name  string
		step  time.Duration
		count int
		from  string
		to    string
	}{
		{"hours", time.Hour, 24, "2026-12-09T15:00:00+08:00", "2026-12-10T15:00:00+08:00"},
		{"windows/24", time.Hour, 24, "2026-12-09T15:00:00+08:00", "2026-12-10T15:00:00+08:00"},
		{"windows/6", 15 * time.Minute, 24, "2026-12-10T08:15:00+08:00", "2026-12-10T14:15:00+08:00"},
		{"windows/1", 5 * time.Minute, 12, "2026-12-10T13:10:00+08:00", "2026-12-10T14:10:00+08:00"},
	} {
		points := trendPoints(t, trend, window.name)
		if len(points) != window.count {
			t.Fatalf("%s: 点数 %d，期望 %d", window.name, len(points), window.count)
		}
		if first := points[0].Time; first != window.from {
			t.Fatalf("%s: 首点开始 %s，期望 %s", window.name, first, window.from)
		}
		last := points[len(points)-1]
		if last.EndTime != window.to {
			t.Fatalf("%s: 末点结束 %s，期望 %s", window.name, last.EndTime, window.to)
		}
		for index, point := range points {
			end := time.UnixMicro(int64(point.EndTS * 1e6)).In(zone)
			if index > 0 && !end.Equal(time.UnixMicro(int64(points[index-1].EndTS*1e6)).Add(window.step)) {
				t.Fatalf("%s: 第 %d 个分桶宽度不是 %s", window.name, index, window.step)
			}
			if end.Minute()%int(window.step.Minutes()) != 0 {
				t.Fatalf("%s: 第 %d 个分桶结束在 %s，不是 %s 的整数倍", window.name, index, end, window.step)
			}
		}
	}
}

func TestTrendsKeepsCurrentPartialBucket(t *testing.T) {
	zone := time.FixedZone("test-local", 8*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "trends.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	now := time.Date(2026, 12, 10, 14, 7, 39, 0, zone)
	for _, request := range []struct {
		at     time.Time
		input  int
		cached int
	}{
		{time.Date(2026, 12, 10, 14, 1, 0, 0, zone), 100, 0},
		{time.Date(2026, 12, 10, 14, 6, 0, 0, zone), 100, 40},
		{time.Date(2026, 12, 10, 14, 7, 0, 0, zone), 100, 0},
	} {
		if _, err := store.DB.ExecContext(context.Background(),
			`INSERT INTO requests(request_id,ts,model,status,client_ip,stream,yuan,peak,input_tokens,output_tokens,cached_tokens,summary,detail_state)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			"id-"+request.at.Format("1504"), request.at.UnixMicro(), "model", "completed", "127.0.0.1", 0, "0", 0,
			request.input, 10, request.cached, []byte(`{}`), "not_captured"); err != nil {
			t.Fatal(err)
		}
	}

	trend, err := store.Trends(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	points := trendPoints(t, trend, "windows/1")
	last := points[len(points)-1]
	// 14:05–14:10 是包含 now 的当前分桶，即使还没走完也要有数
	if last.Time != "2026-12-10T14:05:00+08:00" || last.Input != 200 || last.Cached != 40 {
		t.Fatalf("当前分桶应有 200 输入 / 40 缓存，实际 %d / %d（%s）", last.Input, last.Cached, last.Time)
	}
	// 14:00–14:05 的分桶在窗口内，同样不能丢
	if points[len(points)-2].Input != 100 {
		t.Fatalf("上一分桶丢失: %d", points[len(points)-2].Input)
	}
	if points[len(points)-3].Input != 0 {
		t.Fatalf("空分桶不应有数据: %d", points[len(points)-3].Input)
	}
	if today, ok := trend["today"].(map[string]any); !ok || today["requests"] != int64(3) {
		t.Fatalf("今日统计异常: %#v", trend["today"])
	}
}

func TestWallCeilOnAndBetweenTicks(t *testing.T) {
	zone := time.FixedZone("test-local", 8*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	at := func(hour, minute, second int) time.Time {
		return time.Date(2026, 12, 10, hour, minute, second, 0, zone)
	}
	for _, test := range []struct {
		now  time.Time
		step time.Duration
		want time.Time
	}{
		// 正好落在刻度上时不能再往前跳一格，否则末桶会完全落在未来
		{at(15, 0, 0), time.Hour, at(15, 0, 0)},
		{at(14, 5, 0), time.Hour, at(15, 0, 0)},
		{at(14, 7, 39), 15 * time.Minute, at(14, 15, 0)},
		{at(14, 15, 0), 15 * time.Minute, at(14, 15, 0)},
		{at(14, 7, 39), 5 * time.Minute, at(14, 10, 0)},
		{at(14, 10, 0), 5 * time.Minute, at(14, 10, 0)},
		{at(0, 0, 0), time.Hour, at(0, 0, 0)},
	} {
		if got := wallCeil(test.now, test.step); !got.Equal(test.want) {
			t.Fatalf("wallCeil(%s, %s) = %s，期望 %s", test.now.Format("15:04:05"), test.step, got.Format("15:04:05"), test.want.Format("15:04:05"))
		}
	}
}

// 请求时间戳恰好等于 now 时不能被漏掉（旧实现用 ts < now，整点那一瞬会丢）。
func TestTrendsKeepsRequestAtNow(t *testing.T) {
	zone := time.FixedZone("test-local", 8*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "trends.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, zone)
	if _, err := store.DB.ExecContext(context.Background(),
		`INSERT INTO requests(request_id,ts,model,status,client_ip,stream,yuan,peak,input_tokens,output_tokens,cached_tokens,summary,detail_state)
		 VALUES('exact',?,?,?,?,?,?,?,?,?,?,?,?)`,
		now.UnixMicro(), "model", "completed", "127.0.0.1", 0, "0", 0, 500, 10, 200, []byte(`{}`), "not_captured"); err != nil {
		t.Fatal(err)
	}

	trend, err := store.Trends(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	// 15:00 整点向上取整仍是 15:00，窗口是 [前一天 15:00, 15:00)，末桶 14:00–15:00 为右开区间，
	// 因此这一瞬间的请求不进任何分桶；但「今日消耗 / 请求数」这类累计统计必须算上它。
	hours := trendPoints(t, trend, "hours")
	if last := hours[len(hours)-1]; last.Input != 0 {
		t.Fatalf("15:00 的请求不属于 14:00–15:00 的右开分桶，实际 %d", last.Input)
	}
	if today, ok := trend["today"].(map[string]any); !ok || today["requests"] != int64(1) {
		t.Fatalf("今日统计应包含该请求: %#v", trend["today"])
	}
}

// 夏令时回拨时同一墙钟刻度出现两次，wallCeil 仍不得返回早于 at 的时刻，
// 否则 bins 覆盖不到最近的数据，图表末尾会静默缺一段而 today 统计却是对的。
func TestWallCeilNeverBeforeNowAcrossDSTFallback(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("缺少时区数据库", err)
	}
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	// 2026-11-01 02:00 EDT 回拨到 01:00 EST：01:00–02:00 的墙钟出现两次。
	// 下面这些时刻覆盖重叠小时内的整点、整 15 分钟与整 5 分钟边界。
	first := time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)  // 第一次 01:00 EDT
	second := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC) // 第二次 01:00 EST
	for _, at := range []time.Time{
		first, second,
		first.Add(10 * time.Minute), second.Add(10 * time.Minute),
		second.Add(23 * time.Minute), second.Add(59 * time.Minute),
		second.Add(time.Hour),
	} {
		for _, step := range []time.Duration{time.Hour, 15 * time.Minute, 5 * time.Minute} {
			ceiling := wallCeil(at, step)
			if ceiling.Before(at) {
				t.Fatalf("wallCeil(%s, %s) = %s，早于入参", at.Format(time.RFC3339), step, ceiling.Format(time.RFC3339))
			}
			if ceiling.Sub(at) > step {
				t.Fatalf("wallCeil(%s, %s) = %s，超出一步", at.Format(time.RFC3339), step, ceiling.Format(time.RFC3339))
			}
			local := ceiling.In(zone)
			if local.Minute()%int(step.Minutes()) != 0 || local.Second() != 0 {
				t.Fatalf("wallCeil 结果不在 %s 刻度上: %s", step, local.Format(time.RFC3339))
			}
		}
	}
}

// 回拨当天数据不能被丢：跨切换点插入请求，末桶必须能取到。
func TestTrendsKeepsDataAcrossDSTFallback(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("缺少时区数据库", err)
	}
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "trends.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	// now 落在回拨之后 02:30 EST，窗口跨过整个重叠小时
	now := time.Date(2026, 11, 1, 7, 30, 0, 0, time.UTC)
	for index, at := range []time.Time{
		time.Date(2026, 11, 1, 5, 10, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 6, 10, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 7, 10, 0, 0, time.UTC),
	} {
		if _, err := store.DB.ExecContext(context.Background(),
			`INSERT INTO requests(request_id,ts,model,status,client_ip,stream,yuan,peak,input_tokens,output_tokens,cached_tokens,summary,detail_state)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			"dst-"+string(rune('a'+index)), at.UnixMicro(), "model", "completed", "127.0.0.1", 0, "0", 0,
			100, 1, 50, []byte(`{}`), "not_captured"); err != nil {
			t.Fatal(err)
		}
	}

	trend, err := store.Trends(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	hours := trendPoints(t, trend, "hours")
	sum := int64(0)
	for _, point := range hours {
		sum += point.Input
	}
	if sum != 300 {
		t.Fatalf("回拨当天数据丢失：窗口内合计 %d，期望 300", sum)
	}
}

// 窗口末端向上取整到未来，最后一格只统计到 now：必须标 partial，
// 否则前端会把半个桶读成完整一格，看起来像用量突然下降。
func TestTrendsMarksTrailingPartialBucket(t *testing.T) {
	zone := time.FixedZone("test-local", 8*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "trends.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	// 14:07:39 不在任何整点 / 整 15 分钟 / 整 5 分钟上
	now := time.Date(2026, 12, 10, 14, 7, 39, 0, zone)
	trend, err := store.Trends(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, window := range []struct {
		name     string
		partials int
	}{
		{"hours", 1},
		{"windows/24", 1},
		{"windows/6", 1},
		{"windows/1", 1},
	} {
		points := trendPoints(t, trend, window.name)
		count := 0
		for index, point := range points {
			if point.Partial {
				count++
				if index != len(points)-1 {
					t.Fatalf("%s: 只有最后一格可能是进行中的，实际第 %d 格被标记", window.name, index)
				}
				if point.EndTS <= float64(now.UnixMicro())/1e6 {
					t.Fatalf("%s: 进行中的末格结束时间应晚于 now", window.name)
				}
			}
		}
		if count != window.partials {
			t.Fatalf("%s: 标记为进行中的格数 %d，期望 %d", window.name, count, window.partials)
		}
	}
}

// 恰好落在刻度上时末格是完整的，不应标记 partial。
func TestTrendsLeavesAlignedBucketComplete(t *testing.T) {
	zone := time.FixedZone("test-local", 8*60*60)
	previous := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = previous })

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "trends.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, zone)
	trend, err := store.Trends(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, point := range trendPoints(t, trend, "hours") {
		if point.Partial {
			t.Fatalf("整点对齐时不应有进行中的格: %s", point.Time)
		}
	}
}

func trendPoints(t *testing.T, trend map[string]any, name string) []point {
	t.Helper()
	var value any = trend
	for _, part := range splitWindow(name) {
		object, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("%s 不是对象", name)
		}
		value = object[part]
	}
	items, ok := value.([]point)
	if !ok {
		t.Fatalf("%s 不是分桶列表", name)
	}
	return items
}

func splitWindow(name string) []string {
	for index := 0; index < len(name); index++ {
		if name[index] == '/' {
			return []string{name[:index], name[index+1:]}
		}
	}
	return []string{name}
}
