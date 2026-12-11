package admin

import (
	"maps"
	"testing"
	"time"

	"tokenplangate/server/internal/sub2api"
)

func TestSyncTimesInSystemTimezone(t *testing.T) {
	previous := time.Local
	time.Local = time.FixedZone("Local", 8*60*60)
	t.Cleanup(func() { time.Local = previous })

	last := time.Date(2026, 12, 6, 20, 0, 14, 0, time.UTC).Unix()
	next := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC).Unix()
	reset := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC).Unix()
	status := sub2api.Status{
		LastCalibration: float64(last) + 0.5,
		NextCalibration: next,
		NextReset:       reset,
		Quota:           &sub2api.Quota{UpdatedAt: float64(last) + 0.5},
	}
	want := map[string]string{
		"last_calibration": "2026-12-07T04:00:14+08:00",
		"next_calibration": "2026-12-08T04:00:00+08:00",
		"next_reset":       "2026-12-23T00:00:00+08:00",
		"quota_updated_at": "2026-12-07T04:00:14+08:00",
	}
	if got := syncTimes(status); !maps.Equal(got, want) {
		t.Fatalf("syncTimes() = %v, want %v", got, want)
	}
}
