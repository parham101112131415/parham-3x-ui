package job

import (
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/tgbot"

	"gorm.io/gorm/clause"
)

// claimNotify records a one-shot admin notification and reports whether this
// run won the claim (true = caller should send). The unique index on
// (subject, kind, threshold_key) makes concurrent runs safe: only the insert
// that lands sends.
func claimNotify(subject, kind, thresholdKey string) bool {
	db := database.GetDB()
	if db == nil {
		return false
	}
	row := model.NotifyDedupeState{
		Subject:      subject,
		Kind:         kind,
		ThresholdKey: thresholdKey,
		NotifiedAt:   time.Now().Unix(),
	}
	res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		logger.Warningf("[NotifyDedupe] claim %s/%s failed: %v", subject, kind, res.Error)
		return false
	}
	return res.RowsAffected > 0
}

// rearmNotify deletes dedupe rows of one kind whose subject is no longer in
// the warned state, so the next time it crosses the threshold it warns
// again. active holds every subject currently warned for that kind.
func rearmNotify(kind string, active map[string]bool) {
	db := database.GetDB()
	if db == nil {
		return
	}
	var subjects []string
	if err := db.Model(&model.NotifyDedupeState{}).Where("kind = ?", kind).
		Distinct().Pluck("subject", &subjects).Error; err != nil {
		logger.Warningf("[NotifyDedupe] rearm scan %s failed: %v", kind, err)
		return
	}
	var stale []string
	for _, s := range subjects {
		if !active[s] {
			stale = append(stale, s)
		}
	}
	if len(stale) == 0 {
		return
	}
	if err := db.Where("kind = ? AND subject IN ?", kind, stale).
		Delete(&model.NotifyDedupeState{}).Error; err != nil {
		logger.Warningf("[NotifyDedupe] rearm delete %s failed: %v", kind, err)
	}
}

// notifyAdmins is the default notification sink: Telegram admins. It is a
// no-op when the bot is not running or has no admins configured.
func notifyAdmins(msg string) {
	(&tgbot.Tgbot{}).SendMsgToTgbotAdmins(msg)
}
