package job

import (
	"fmt"
	"html"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// InboundQuotaJob enforces the per-inbound traffic quota (inbounds.total,
// bytes; 0 = unlimited) and notifies Telegram admins once when an inbound
// hits it. The traffic poll's disableInvalidInbounds already disables local
// inbounds at quota on every tick; this job is the safety net for any path
// that misses (and the only place that notifies). It disables through
// SetInboundEnable so the running config is reconciled, then asks xray to
// restart if the service says one is needed. Dropping back under quota
// (traffic reset / quota raised) re-arms the notification.
type InboundQuotaJob struct {
	inboundService service.InboundService
	settingService service.SettingService
	xrayService    service.XrayService
	notify         func(string)
}

func NewInboundQuotaJob() *InboundQuotaJob {
	return &InboundQuotaJob{notify: notifyAdmins}
}

func (j *InboundQuotaJob) Run() {
	db := database.GetDB()
	if db == nil {
		return
	}
	notifyEnable, _ := j.settingService.GetInboundQuotaNotifyEnable()

	var inbounds []model.Inbound
	if err := db.Model(&model.Inbound{}).
		Select("id", "remark", "tag", "up", "down", "total", "enable", "node_id").
		Where("total > 0 AND node_id IS NULL").Find(&inbounds).Error; err != nil {
		logger.Warning("[InboundQuota] load inbounds failed:", err)
		return
	}

	active := make(map[string]bool)
	needRestart := false
	for _, ib := range inbounds {
		used := ib.Up + ib.Down
		if used < ib.Total {
			continue
		}
		subject := fmt.Sprintf("inbound:%d", ib.Id)
		active[subject] = true
		if ib.Enable {
			nr, err := j.inboundService.SetInboundEnable(ib.Id, false)
			if err != nil {
				logger.Warningf("[InboundQuota] disable inbound %d failed: %v", ib.Id, err)
				continue
			}
			if nr {
				needRestart = true
			}
			logger.Warningf("[InboundQuota] inbound %d (%s) disabled: %d/%d bytes", ib.Id, ib.Tag, used, ib.Total)
		}
		if notifyEnable && claimNotify(subject, "inbound-quota", fmt.Sprintf("%d", ib.Total)) {
			name := ib.Remark
			if name == "" {
				name = ib.Tag
			}
			j.notify(fmt.Sprintf("🚫 <b>Inbound traffic quota reached</b>\nInbound: <code>%s</code> (#%d)\nUsed: %s / %s\nThe inbound has been disabled.",
				html.EscapeString(name), ib.Id, humanBytes(used), humanBytes(ib.Total)))
		}
	}
	if needRestart {
		j.xrayService.SetToNeedRestart()
	}
	rearmNotify("inbound-quota", active)
}
