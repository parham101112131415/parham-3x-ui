package model

// AuditLog is one recorded panel change: who did what, from where, and
// whether it succeeded. Rows are written by the audit middleware for
// mutating /panel/api routes and directly by the login/logout handlers.
// Request bodies are never stored (they can carry passwords and tokens);
// Target carries only route identifiers such as a client email or inbound id.
type AuditLog struct {
	Id        int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId    int    `json:"userId" gorm:"index;default:0"`
	Username  string `json:"username" gorm:"index;size:128"`
	IP        string `json:"ip" gorm:"size:64"`
	Action    string `json:"action" gorm:"index;size:64"` // e.g. client.create, login.fail
	Target    string `json:"target" gorm:"size:256"`
	Method    string `json:"method" gorm:"size:8"`
	Path      string `json:"path" gorm:"size:256"` // route pattern, not the concrete URL
	Status    int    `json:"status" gorm:"default:0"`
	Success   bool   `json:"success" gorm:"default:false"`
	Detail    string `json:"detail" gorm:"size:256"`
	CreatedAt int64  `json:"createdAt" gorm:"index"` // unix seconds
}
