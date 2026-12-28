package service

import (
	"errors"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Test clients (item 19): created with testHours > 0, they carry a
// model.TestClient marker with an absolute autoDeleteAt. The client's own
// ExpiryTime is also capped at autoDeleteAt so the normal expiry machinery
// disables it on time even if the cleanup job runs late; the job then deletes
// the client outright. See internal/web/job/test_client_cleanup_job.go.

// capExpiryForTestClient lowers a client's expiry to the auto-delete moment
// unless it already expires sooner. A delayed-start (negative) expiry is left
// alone: the wall-clock auto-delete still applies.
func capExpiryForTestClient(c *model.Client, autoDeleteAt int64) {
	if c.ExpiryTime == 0 || c.ExpiryTime > autoDeleteAt {
		c.ExpiryTime = autoDeleteAt
	}
}

// markTestClientByEmail upserts the marker for an existing client record.
func markTestClientByEmail(email string, autoDeleteAt int64) error {
	var rec model.ClientRecord
	if err := database.GetDB().Select("id", "email").Where("email = ?", email).First(&rec).Error; err != nil {
		return err
	}
	row := model.TestClient{ClientId: rec.Id, Email: rec.Email, AutoDeleteAt: autoDeleteAt}
	return database.GetDB().Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "client_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"email", "auto_delete_at"}),
	}).Create(&row).Error
}

// MarkTestClient turns an existing client into a test client deleting itself
// after testHours, capping its expiry at the same moment.
func (s *ClientService) MarkTestClient(inboundSvc *InboundService, email string, testHours float64) (int64, bool, error) {
	if testHours <= 0 {
		return 0, false, common.NewError("testHours must be positive")
	}
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return 0, false, err
	}
	autoDeleteAt := time.Now().Add(time.Duration(testHours * float64(time.Hour))).UnixMilli()
	client := rec.ToClient()
	capExpiryForTestClient(client, autoDeleteAt)
	needRestart, err := s.UpdateByEmail(inboundSvc, email, *client, rec.LimitHwid)
	if err != nil {
		return 0, needRestart, err
	}
	if err := markTestClientByEmail(email, autoDeleteAt); err != nil {
		return 0, needRestart, err
	}
	return autoDeleteAt, needRestart, nil
}

// UnmarkTestClient removes the marker; the client (and its capped expiry)
// stays as-is for the operator to adjust.
func (s *ClientService) UnmarkTestClient(email string) error {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return err
	}
	return database.GetDB().Where("client_id = ?", rec.Id).Delete(&model.TestClient{}).Error
}

// TestClientInfo is the API view of a marker, email resolved live so a rename
// shows the current address.
type TestClientInfo struct {
	Email        string `json:"email"`
	ClientId     int    `json:"clientId"`
	AutoDeleteAt int64  `json:"autoDeleteAt"`
}

func (s *ClientService) ListTestClients() ([]TestClientInfo, error) {
	var rows []model.TestClient
	if err := database.GetDB().Order("auto_delete_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]TestClientInfo, 0, len(rows))
	for _, row := range rows {
		info := TestClientInfo{Email: row.Email, ClientId: row.ClientId, AutoDeleteAt: row.AutoDeleteAt}
		var rec model.ClientRecord
		if err := database.GetDB().Select("email").First(&rec, row.ClientId).Error; err == nil {
			info.Email = rec.Email
		}
		out = append(out, info)
	}
	return out, nil
}

// AutoDeleteAtForEmail returns the marker deadline for a client, 0 if it is
// not a test client.
func (s *ClientService) AutoDeleteAtForEmail(email string) int64 {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return 0
	}
	var row model.TestClient
	if err := database.GetDB().Where("client_id = ?", rec.Id).First(&row).Error; err != nil {
		return 0
	}
	return row.AutoDeleteAt
}

// CleanupExpiredTestClients deletes every test client whose autoDeleteAt has
// passed, through the normal DeleteByEmail path (settings JSON, normalized
// row, traffic), and drops markers whose client is already gone. Returns the
// deleted emails and whether xray needs a restart.
func (s *ClientService) CleanupExpiredTestClients(inboundSvc *InboundService, nowMs int64) ([]string, bool, error) {
	var rows []model.TestClient
	if err := database.GetDB().Where("auto_delete_at <= ?", nowMs).
		Order("auto_delete_at ASC").Find(&rows).Error; err != nil {
		return nil, false, err
	}
	deleted := []string{}
	needRestart := false
	var firstErr error
	for _, row := range rows {
		var rec model.ClientRecord
		err := database.GetDB().Select("id", "email").First(&rec, row.ClientId).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Client already deleted by hand; the marker is stale.
			_ = database.GetDB().Delete(&model.TestClient{}, row.Id).Error
			continue
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		nr, delErr := s.DeleteByEmail(inboundSvc, rec.Email, false)
		needRestart = needRestart || nr
		if delErr != nil {
			logger.Warningf("test client cleanup: delete %s: %v", rec.Email, delErr)
			if firstErr == nil {
				firstErr = delErr
			}
			continue // keep the marker so the next run retries
		}
		_ = database.GetDB().Delete(&model.TestClient{}, row.Id).Error
		deleted = append(deleted, rec.Email)
	}
	return deleted, needRestart, firstErr
}
