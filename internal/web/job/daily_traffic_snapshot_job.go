package job

import (
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// DailyTrafficSnapshotJob records today's per-client traffic delta for the
// daily-stats history. It is idempotent within a day, so running it hourly
// (recommended) keeps today's row fresh and bounds the loss if the panel is
// down at midnight: the first run of a new day attributes everything since
// the last snapshot to the new day.
type DailyTrafficSnapshotJob struct {
	stats service.DailyStatsService
	now   func() time.Time
}

func NewDailyTrafficSnapshotJob() *DailyTrafficSnapshotJob {
	return &DailyTrafficSnapshotJob{now: time.Now}
}

func (j *DailyTrafficSnapshotJob) Run() {
	now := j.now()
	if err := j.stats.SnapshotDailyTraffic(now); err != nil {
		logger.Warning("[DailyStats] snapshot failed:", err)
		return
	}
	j.stats.PruneDailyTraffic(400, now)
}
