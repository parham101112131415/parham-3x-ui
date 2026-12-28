package model

// Plan is a reusable client package template: a traffic quota plus a
// duration, optionally priced. Applying a plan to a client sets the client's
// TotalGB (bytes, matching model.Client.TotalGB) and ExpiryTime; the plan row
// itself is only a template, clients keep no foreign key to it, so editing or
// deleting a plan never rewrites live clients.
type Plan struct {
	Id           int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Name         string `json:"name" gorm:"uniqueIndex;not null"`
	TotalGB      int64  `json:"totalGB" gorm:"column:total_gb;default:0"`           // quota in bytes, 0 = unlimited
	DurationDays int    `json:"durationDays" gorm:"column:duration_days;default:0"` // 0 = no expiry
	Price        int64  `json:"price" gorm:"default:0"`                             // optional, operator's currency unit (e.g. toman), 0 = unset
	CreatedAt    int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt    int64  `json:"updatedAt" gorm:"autoUpdateTime:milli"`
}

func (Plan) TableName() string { return "plans" }

// TestClient marks a client as a throwaway test account that must be deleted
// outright (not merely disabled at expiry) once AutoDeleteAt passes. It lives
// in its own table rather than as a column on clients: the clients row is
// rebuilt from inbound settings JSON on every sync, and a settings-carried
// flag would be wiped by any editor round-trip that omits it. Keyed by the
// client record id (email kept only as a display snapshot) so a rename cannot
// orphan the marker, and a deleted-then-recreated email gets a fresh id that
// the stale row can never match.
type TestClient struct {
	Id           int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ClientId     int    `json:"clientId" gorm:"uniqueIndex;column:client_id;not null"`
	Email        string `json:"email" gorm:"index;not null"`
	AutoDeleteAt int64  `json:"autoDeleteAt" gorm:"column:auto_delete_at;index;not null"` // unix millis
	CreatedAt    int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
}

func (TestClient) TableName() string { return "test_clients" }
