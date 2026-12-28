package service

import (
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Audit retention: keep at most this many rows and nothing older than
// auditMaxAgeSecs. Pruning runs inside RecordAuditLog, throttled so the
// common insert stays a single statement.
const (
	AuditMaxRows    = 5000
	auditMaxAgeSecs = 90 * 24 * 3600
	auditPruneEvery = 50 // prune when the new row id is a multiple of this
)

// RecordAuditLog appends one audit row. Best-effort: failures are logged,
// never returned, so auditing can never break the action being audited.
func RecordAuditLog(entry model.AuditLog) {
	db := database.GetDB()
	if db == nil {
		return
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = time.Now().Unix()
	}
	entry.Username = truncateAudit(entry.Username, 128)
	entry.Action = truncateAudit(entry.Action, 64)
	entry.Target = truncateAudit(entry.Target, 256)
	entry.Path = truncateAudit(entry.Path, 256)
	entry.Detail = truncateAudit(entry.Detail, 256)
	if err := db.Create(&entry).Error; err != nil {
		logger.Warning("[Audit] record failed:", err)
		return
	}
	if entry.Id%auditPruneEvery != 0 {
		return
	}
	// Age cap, then count cap (keep the newest AuditMaxRows ids).
	if err := db.Where("created_at < ?", entry.CreatedAt-auditMaxAgeSecs).
		Delete(&model.AuditLog{}).Error; err != nil {
		logger.Warning("[Audit] age prune failed:", err)
	}
	var cutoffID int64
	err := db.Model(&model.AuditLog{}).Select("id").
		Order("id DESC").Offset(AuditMaxRows).Limit(1).Scan(&cutoffID).Error
	if err == nil && cutoffID > 0 {
		if err := db.Where("id <= ?", cutoffID).Delete(&model.AuditLog{}).Error; err != nil {
			logger.Warning("[Audit] count prune failed:", err)
		}
	}
}

func truncateAudit(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max]
	}
	return s
}

// AuditLogFilter narrows ListAuditLogs. Zero values mean "no filter".
type AuditLogFilter struct {
	Action   string // exact, or prefix when it ends with ".*"
	Username string
	IP       string
	Search   string // substring over action/target/username/detail
	From     int64  // unix seconds, inclusive
	To       int64  // unix seconds, inclusive
	Page     int    // 1-based
	PageSize int    // clamped to [1, 200], default 50
}

// AuditLogPage is one page of audit rows, newest first.
type AuditLogPage struct {
	Items    []model.AuditLog `json:"items"`
	Total    int64            `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
}

func ListAuditLogs(f AuditLogFilter) (AuditLogPage, error) {
	page := AuditLogPage{Items: []model.AuditLog{}, Page: f.Page, PageSize: f.PageSize}
	if page.Page < 1 {
		page.Page = 1
	}
	if page.PageSize < 1 {
		page.PageSize = 50
	}
	if page.PageSize > 200 {
		page.PageSize = 200
	}
	db := database.GetDB()
	if db == nil {
		return page, nil
	}
	q := db.Model(&model.AuditLog{})
	if f.Action != "" {
		if prefix, ok := strings.CutSuffix(f.Action, ".*"); ok {
			q = q.Where("action LIKE ?", prefix+".%")
		} else {
			q = q.Where("action = ?", f.Action)
		}
	}
	if f.Username != "" {
		q = q.Where("username = ?", f.Username)
	}
	if f.IP != "" {
		q = q.Where("ip = ?", f.IP)
	}
	if f.From > 0 {
		q = q.Where("created_at >= ?", f.From)
	}
	if f.To > 0 {
		q = q.Where("created_at <= ?", f.To)
	}
	if f.Search != "" {
		like := "%" + f.Search + "%"
		q = q.Where("action LIKE ? OR target LIKE ? OR username LIKE ? OR detail LIKE ?",
			like, like, like, like)
	}
	if err := q.Count(&page.Total).Error; err != nil {
		return page, err
	}
	err := q.Order("id DESC").
		Limit(page.PageSize).Offset((page.Page - 1) * page.PageSize).
		Find(&page.Items).Error
	return page, err
}
