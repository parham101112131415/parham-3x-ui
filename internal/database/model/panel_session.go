package model

// PanelSession is the server-side registry row for one cookie login session.
// The cookie itself is client-side (gorilla cookie store), so on login the
// panel mints a random session id, stores only its SHA-256 hash here, and
// puts the raw id inside the signed cookie payload. Auth checks look the
// hash up: a missing or revoked row rejects the cookie, which is what makes
// per-session "kick" possible without bumping the user's LoginEpoch (that
// mechanism still exists and kills every session at once).
type PanelSession struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	SessionHash string `json:"-" gorm:"uniqueIndex;size:64"`
	UserId      int    `json:"userId" gorm:"index"`
	Username    string `json:"username" gorm:"size:128"`
	LoginIP     string `json:"loginIp" gorm:"size:64"`
	IP          string `json:"ip" gorm:"size:64"` // last-seen IP (updates when it changes)
	UserAgent   string `json:"userAgent" gorm:"size:512"`
	Device      string `json:"device" gorm:"size:128"`
	Browser     string `json:"browser" gorm:"size:64"`
	OS          string `json:"os" gorm:"size:64"`
	City        string `json:"city" gorm:"size:128"`
	Country     string `json:"country" gorm:"size:128"`
	ISP         string `json:"isp" gorm:"size:256"`
	LoginAt     int64  `json:"loginAt" gorm:"index"` // unix seconds
	LastSeenAt  int64  `json:"lastSeenAt" gorm:"index"`
	RevokedAt   int64  `json:"revokedAt" gorm:"default:0"` // 0 = active
}
