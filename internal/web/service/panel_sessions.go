package service

import (
	"errors"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
)

// PanelSessionView is one active login session as shown in the sessions
// list. SessionHash is never exposed; Id is the kick handle.
type PanelSessionView struct {
	model.PanelSession
	Current bool `json:"current"`
}

// ListPanelSessions returns active (non-revoked) sessions, most recently
// seen first, flagging the caller's own via currentHash ("" for API-token
// callers, who have no cookie session).
func ListPanelSessions(currentHash string) ([]PanelSessionView, error) {
	views := []PanelSessionView{}
	db := database.GetDB()
	if db == nil {
		return views, nil
	}
	var rows []model.PanelSession
	err := db.Where("revoked_at = 0").Order("last_seen_at DESC").Find(&rows).Error
	if err != nil {
		return views, err
	}
	for _, row := range rows {
		views = append(views, PanelSessionView{
			PanelSession: row,
			Current:      currentHash != "" && row.SessionHash == currentHash,
		})
	}
	return views, nil
}

// KickPanelSession revokes one session by registry id. The kicked cookie
// fails its next auth check. Returns the kicked row for audit purposes.
func KickPanelSession(id int64) (*model.PanelSession, error) {
	db := database.GetDB()
	if db == nil {
		return nil, errors.New("database unavailable")
	}
	var row model.PanelSession
	if err := db.Where("id = ? AND revoked_at = 0", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("session not found or already kicked")
		}
		return nil, err
	}
	if err := db.Model(&model.PanelSession{}).Where("id = ?", id).
		Update("revoked_at", time.Now().Unix()).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// KickOtherPanelSessions revokes every active session except the caller's.
func KickOtherPanelSessions(currentHash string) (int64, error) {
	db := database.GetDB()
	if db == nil {
		return 0, errors.New("database unavailable")
	}
	q := db.Model(&model.PanelSession{}).Where("revoked_at = 0")
	if currentHash != "" {
		q = q.Where("session_hash <> ?", currentHash)
	}
	res := q.Update("revoked_at", time.Now().Unix())
	return res.RowsAffected, res.Error
}
