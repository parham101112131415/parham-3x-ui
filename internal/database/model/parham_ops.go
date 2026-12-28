package model

// NotifyDedupeState records that a one-shot admin notification already fired
// for a subject at a given threshold, so warning jobs (client expiry/traffic,
// inbound quota) notify once per threshold instead of every run. The row is
// deleted again when the subject leaves the warned state (renewed, traffic
// reset, quota raised), which re-arms the warning for the next cycle.
type NotifyDedupeState struct {
	Id           int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Subject      string `json:"subject" gorm:"uniqueIndex:idx_notify_dedupe,priority:1;not null"` // client email, or "inbound:<id>"
	Kind         string `json:"kind" gorm:"uniqueIndex:idx_notify_dedupe,priority:2;not null"`    // expiry | traffic | inbound-quota
	ThresholdKey string `json:"thresholdKey" gorm:"uniqueIndex:idx_notify_dedupe,priority:3;not null"`
	NotifiedAt   int64  `json:"notifiedAt" gorm:"default:0"` // unix seconds
}

func (NotifyDedupeState) TableName() string { return "notify_dedupe_states" }

// DailyClientTraffic is one client's traffic for one panel-local calendar
// day. Up/Down are that day's delta in bytes; CumUp/CumDown are the
// client_traffics cumulative counters at snapshot time, kept so the next
// snapshot can compute its delta (and so a counter reset is detectable:
// cumulative going backwards means the delta is the new cumulative itself).
type DailyClientTraffic struct {
	Id      int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Date    string `json:"date" gorm:"uniqueIndex:idx_daily_client_traffic,priority:1;index;not null"` // YYYY-MM-DD, panel-local
	Email   string `json:"email" gorm:"uniqueIndex:idx_daily_client_traffic,priority:2;index;not null"`
	Up      int64  `json:"up" gorm:"default:0"`
	Down    int64  `json:"down" gorm:"default:0"`
	CumUp   int64  `json:"cumUp" gorm:"default:0"`
	CumDown int64  `json:"cumDown" gorm:"default:0"`
}

func (DailyClientTraffic) TableName() string { return "daily_client_traffics" }
