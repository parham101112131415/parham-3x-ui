package job

import (
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// ScheduledXrayRestartJob restarts xray once a day at the panel-local time
// configured in the xrayDailyRestartTime setting ("HH:MM", empty = off).
// It is meant to run every minute; the last-fired date is kept in memory so
// the restart fires once even if the job ticks several times inside the
// target minute. A panel restart inside the target minute can therefore
// re-fire it once — harmless, and preferable to persisting state for this.
type ScheduledXrayRestartJob struct {
	settingService service.SettingService
	restart        func() error
	now            func() time.Time

	mu        sync.Mutex
	lastFired string // YYYY-MM-DD of the last restart
}

func NewScheduledXrayRestartJob() *ScheduledXrayRestartJob {
	return &ScheduledXrayRestartJob{
		restart: func() error { return (&service.XrayService{}).RestartXray(true) },
		now:     time.Now,
	}
}

func (j *ScheduledXrayRestartJob) Run() {
	target, err := j.settingService.GetXrayDailyRestartTime()
	if err != nil || strings.TrimSpace(target) == "" {
		return
	}
	loc, err := j.settingService.GetTimeLocation()
	if err != nil || loc == nil {
		loc = time.Local
	}
	now := j.now().In(loc)
	if now.Format("15:04") != strings.TrimSpace(target) {
		return
	}
	today := now.Format("2006-01-02")
	j.mu.Lock()
	if j.lastFired == today {
		j.mu.Unlock()
		return
	}
	j.lastFired = today
	j.mu.Unlock()

	logger.Infof("[ScheduledRestart] daily xray restart at %s", target)
	if err := j.restart(); err != nil {
		logger.Warning("[ScheduledRestart] xray restart failed:", err)
	}
}
