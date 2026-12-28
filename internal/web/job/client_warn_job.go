package job

import (
	"fmt"
	"html"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// ClientWarnJob warns Telegram admins about clients that are about to expire
// (within expiryWarnDays) or have used at least trafficWarnPercent of their
// traffic total. Each client is warned once per threshold: the expiry
// threshold is the expiry timestamp itself (a renewal moves it and warns
// again), the traffic threshold is the client's total. Leaving the warned
// state (renewal, traffic reset) re-arms the warning.
type ClientWarnJob struct {
	settingService service.SettingService
	notify         func(string)
	now            func() time.Time
}

func NewClientWarnJob() *ClientWarnJob {
	return &ClientWarnJob{notify: notifyAdmins, now: time.Now}
}

func (j *ClientWarnJob) Run() {
	db := database.GetDB()
	if db == nil {
		return
	}
	expiryEnable, _ := j.settingService.GetExpiryWarnEnable()
	trafficEnable, _ := j.settingService.GetTrafficWarnEnable()
	if !expiryEnable && !trafficEnable {
		return
	}
	days, _ := j.settingService.GetExpiryWarnDays()
	pct, _ := j.settingService.GetTrafficWarnPercent()
	now := j.now()
	nowMs := now.UnixMilli()
	expiryLimitMs := now.Add(time.Duration(days) * 24 * time.Hour).UnixMilli()

	var clients []xray.ClientTraffic
	if err := db.Model(&xray.ClientTraffic{}).
		Select("email", "up", "down", "total", "expiry_time").
		Where("enable = ?", true).Find(&clients).Error; err != nil {
		logger.Warning("[ClientWarn] load clients failed:", err)
		return
	}

	expiryActive := make(map[string]bool)
	trafficActive := make(map[string]bool)
	for _, c := range clients {
		if c.Email == "" {
			continue
		}
		if expiryEnable && c.ExpiryTime > nowMs && c.ExpiryTime <= expiryLimitMs {
			expiryActive[c.Email] = true
			key := fmt.Sprintf("%d", c.ExpiryTime)
			if claimNotify(c.Email, "expiry", key) {
				left := time.UnixMilli(c.ExpiryTime).Sub(now).Round(time.Hour)
				j.notify(fmt.Sprintf("⏳ <b>Client expiring soon</b>\nEmail: <code>%s</code>\nExpires: %s (in %s)",
					html.EscapeString(c.Email),
					time.UnixMilli(c.ExpiryTime).Format("2006-01-02 15:04"),
					left))
			}
		}
		if trafficEnable && c.Total > 0 {
			used := c.Up + c.Down
			if used*100 >= c.Total*int64(pct) {
				trafficActive[c.Email] = true
				key := fmt.Sprintf("%d", c.Total)
				if claimNotify(c.Email, "traffic", key) {
					j.notify(fmt.Sprintf("📊 <b>Client traffic almost used up</b>\nEmail: <code>%s</code>\nUsed: %s / %s (%d%%)",
						html.EscapeString(c.Email),
						humanBytes(used), humanBytes(c.Total), used*100/c.Total))
				}
			}
		}
	}
	if expiryEnable {
		rearmNotify("expiry", expiryActive)
	}
	if trafficEnable {
		rearmNotify("traffic", trafficActive)
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
