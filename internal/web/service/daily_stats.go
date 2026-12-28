package service

import (
	"encoding/csv"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"gorm.io/gorm/clause"
)

// DailyStatsService keeps per-client per-day traffic history. There was no
// history table before: client_traffics only holds cumulative counters, so
// the snapshot job diffs them against the previous snapshot's cumulative
// values. Snapshotting is idempotent within a day — running it again later
// the same day grows today's delta to include the newer counters.
type DailyStatsService struct {
	SettingService
}

const dailyDateLayout = "2006-01-02"

// SnapshotDailyTraffic records today's delta for every client. The first
// snapshot ever (or for a new client) has no baseline, so its delta is 0
// and only the cumulative baseline is stored — counting the client's whole
// lifetime traffic as "today" would poison the history. A cumulative
// counter that went backwards (traffic reset) makes the delta the new
// cumulative value itself.
func (s *DailyStatsService) SnapshotDailyTraffic(now time.Time) error {
	db := database.GetDB()
	if db == nil {
		return fmt.Errorf("database not initialized")
	}
	loc, err := s.GetTimeLocation()
	if err != nil || loc == nil {
		loc = time.Local
	}
	today := now.In(loc).Format(dailyDateLayout)

	var clients []xray.ClientTraffic
	if err := db.Model(&xray.ClientTraffic{}).Select("email", "up", "down").
		Where("email <> ''").Find(&clients).Error; err != nil {
		return err
	}
	if len(clients) == 0 {
		return nil
	}

	// Baseline: each client's most recent snapshot before today.
	type baseline struct{ cumUp, cumDown int64 }
	bases := make(map[string]baseline)
	var prev []model.DailyClientTraffic
	if err := db.Model(&model.DailyClientTraffic{}).
		Where("date < ?", today).Order("date DESC").Find(&prev).Error; err != nil {
		return err
	}
	for _, p := range prev {
		if _, seen := bases[p.Email]; !seen {
			bases[p.Email] = baseline{p.CumUp, p.CumDown}
		}
	}
	// Today's existing rows: their stored delta already covers up to their
	// CumUp/CumDown, so a re-snapshot adds only the increment since.
	todayRows := make(map[string]model.DailyClientTraffic)
	var existing []model.DailyClientTraffic
	if err := db.Model(&model.DailyClientTraffic{}).Where("date = ?", today).Find(&existing).Error; err != nil {
		return err
	}
	for _, e := range existing {
		todayRows[e.Email] = e
	}

	rows := make([]model.DailyClientTraffic, 0, len(clients))
	for _, c := range clients {
		row := model.DailyClientTraffic{Date: today, Email: c.Email, CumUp: c.Up, CumDown: c.Down}
		if cur, ok := todayRows[c.Email]; ok {
			row.Up = cur.Up + deltaSince(cur.CumUp, c.Up)
			row.Down = cur.Down + deltaSince(cur.CumDown, c.Down)
		} else if base, ok := bases[c.Email]; ok {
			row.Up = deltaSince(base.cumUp, c.Up)
			row.Down = deltaSince(base.cumDown, c.Down)
		}
		rows = append(rows, row)
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "date"}, {Name: "email"}},
		DoUpdates: clause.AssignmentColumns([]string{"up", "down", "cum_up", "cum_down"}),
	}).CreateInBatches(rows, 500).Error
}

// deltaSince is the traffic accrued between two cumulative readings. A
// reading lower than the baseline means the counter was reset in between,
// so everything currently on it accrued after the reset.
func deltaSince(base, cur int64) int64 {
	if cur < base {
		return cur
	}
	return cur - base
}

// DailyTotal is one day's summed traffic across all clients.
type DailyTotal struct {
	Date  string `json:"date"`
	Up    int64  `json:"up"`
	Down  int64  `json:"down"`
	Total int64  `json:"total"`
}

// DailyTopClient is one client's summed traffic over a window.
type DailyTopClient struct {
	Email string `json:"email"`
	Up    int64  `json:"up"`
	Down  int64  `json:"down"`
	Total int64  `json:"total"`
}

// DailyStats is the daily-stats API payload: per-day totals (oldest first,
// zero-filled for days without snapshots) plus the top clients of the window.
type DailyStats struct {
	Days       []DailyTotal     `json:"days"`
	TopClients []DailyTopClient `json:"topClients"`
}

func clampDays(days int) int {
	if days < 1 {
		return 30
	}
	if days > 366 {
		return 366
	}
	return days
}

// GetDailyStats returns totals for the last `days` panel-local days
// (including today) and the `top` heaviest clients in that window.
func (s *DailyStatsService) GetDailyStats(days, top int, now time.Time) (*DailyStats, error) {
	db := database.GetDB()
	if db == nil {
		return nil, fmt.Errorf("database not initialized")
	}
	days = clampDays(days)
	if top < 1 {
		top = 10
	}
	if top > 100 {
		top = 100
	}
	loc, err := s.GetTimeLocation()
	if err != nil || loc == nil {
		loc = time.Local
	}
	today := now.In(loc)
	since := today.AddDate(0, 0, -(days - 1)).Format(dailyDateLayout)

	var rows []model.DailyClientTraffic
	if err := db.Model(&model.DailyClientTraffic{}).Where("date >= ?", since).Find(&rows).Error; err != nil {
		return nil, err
	}
	byDate := make(map[string]*DailyTotal)
	byEmail := make(map[string]*DailyTopClient)
	for _, r := range rows {
		d := byDate[r.Date]
		if d == nil {
			d = &DailyTotal{Date: r.Date}
			byDate[r.Date] = d
		}
		d.Up += r.Up
		d.Down += r.Down
		e := byEmail[r.Email]
		if e == nil {
			e = &DailyTopClient{Email: r.Email}
			byEmail[r.Email] = e
		}
		e.Up += r.Up
		e.Down += r.Down
	}
	out := &DailyStats{Days: make([]DailyTotal, 0, days), TopClients: []DailyTopClient{}}
	for i := days - 1; i >= 0; i-- {
		date := today.AddDate(0, 0, -i).Format(dailyDateLayout)
		if d := byDate[date]; d != nil {
			d.Total = d.Up + d.Down
			out.Days = append(out.Days, *d)
		} else {
			out.Days = append(out.Days, DailyTotal{Date: date})
		}
	}
	for _, e := range byEmail {
		e.Total = e.Up + e.Down
		out.TopClients = append(out.TopClients, *e)
	}
	sort.Slice(out.TopClients, func(i, j int) bool {
		if out.TopClients[i].Total != out.TopClients[j].Total {
			return out.TopClients[i].Total > out.TopClients[j].Total
		}
		return out.TopClients[i].Email < out.TopClients[j].Email
	})
	if len(out.TopClients) > top {
		out.TopClients = out.TopClients[:top]
	}
	return out, nil
}

// WriteDailyStatsCSV streams per-client per-day rows for the last `days`
// days as CSV (date,email,up,down,total; bytes).
func (s *DailyStatsService) WriteDailyStatsCSV(w io.Writer, days int, now time.Time) error {
	db := database.GetDB()
	if db == nil {
		return fmt.Errorf("database not initialized")
	}
	days = clampDays(days)
	loc, err := s.GetTimeLocation()
	if err != nil || loc == nil {
		loc = time.Local
	}
	since := now.In(loc).AddDate(0, 0, -(days - 1)).Format(dailyDateLayout)
	var rows []model.DailyClientTraffic
	if err := db.Model(&model.DailyClientTraffic{}).Where("date >= ?", since).
		Order("date ASC, email ASC").Find(&rows).Error; err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"date", "email", "up", "down", "total"}); err != nil {
		return err
	}
	for _, r := range rows {
		rec := []string{r.Date, r.Email,
			fmt.Sprintf("%d", r.Up), fmt.Sprintf("%d", r.Down), fmt.Sprintf("%d", r.Up+r.Down)}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// PruneDailyTraffic deletes snapshots older than keepDays (default 400).
func (s *DailyStatsService) PruneDailyTraffic(keepDays int, now time.Time) {
	db := database.GetDB()
	if db == nil {
		return
	}
	if keepDays < 1 {
		keepDays = 400
	}
	loc, err := s.GetTimeLocation()
	if err != nil || loc == nil {
		loc = time.Local
	}
	cutoff := now.In(loc).AddDate(0, 0, -keepDays).Format(dailyDateLayout)
	if err := db.Where("date < ?", cutoff).Delete(&model.DailyClientTraffic{}).Error; err != nil {
		logger.Warning("[DailyStats] prune failed:", err)
	}
}
