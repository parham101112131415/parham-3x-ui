package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/middleware"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/session"
)

// securityTestEngine wires the real login handler + security center +
// audit middleware the way api.go will, over a fresh migrated DB
// (seeded admin/admin).
func securityTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	// Reset the process-wide limiter so tests don't leak lockouts.
	defaultLoginLimiter = newLoginLimiter(loginLimitMaxFailures, loginLimitWindow, loginLimitCooldown)
	engine := gin.New()
	engine.Use(sessions.Sessions("3x-ui", cookie.NewStore([]byte("security-test-secret-0123456789"))))
	idx := &IndexController{}
	engine.POST("/login", idx.login)
	engine.POST("/logout", idx.logout)
	api := engine.Group("/panel/api")
	api.Use(func(c *gin.Context) {
		if !session.IsLogin(c) {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Next()
	})
	api.Use(middleware.AuditMiddleware(getRemoteIp))
	NewSecurityCenterController(api)
	api.POST("/clients/add", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	return engine
}

func postJSON(engine *gin.Engine, path, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.23:12345"
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func getReq(engine *gin.Engine, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "198.51.100.23:12345"
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func loginOK(t *testing.T, engine *gin.Engine) []*http.Cookie {
	t.Helper()
	rec := postJSON(engine, "/login", `{"username":"admin","password":"admin"}`, nil)
	if !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("login failed: %s", rec.Body.String())
	}
	return rec.Result().Cookies()
}

func TestLoginLockoutBlocksCorrectPasswordAndUnblock(t *testing.T) {
	engine := securityTestEngine(t)
	for i := range 5 {
		rec := postJSON(engine, "/login", `{"username":"admin","password":"wrong"}`, nil)
		if strings.Contains(rec.Body.String(), `"success":true`) {
			t.Fatalf("wrong-password attempt %d succeeded", i+1)
		}
	}
	// Correct password is now refused by the lockout.
	rec := postJSON(engine, "/login", `{"username":"admin","password":"admin"}`, nil)
	if strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatal("correct password accepted during lockout")
	}
	st := defaultLoginLimiter.status()
	if len(st.Entries) != 1 || !st.Entries[0].Blocked || st.Entries[0].IP != "198.51.100.23" {
		t.Fatalf("limiter status = %+v", st)
	}
	// Audit captured the failures, including the locked-out attempt.
	page, err := service.ListAuditLogs(service.AuditLogFilter{Action: "login.fail", PageSize: 50})
	if err != nil || page.Total != 6 {
		t.Fatalf("login.fail audit total = %d err=%v, want 6", page.Total, err)
	}
	// Unblock, then the correct password works again.
	if removed := defaultLoginLimiter.unblock("198.51.100.23", "admin"); removed != 1 {
		t.Fatalf("unblock removed %d, want 1", removed)
	}
	loginOK(t, engine)
}

func TestSecurityCenterSessionsAuditAndLimiter(t *testing.T) {
	engine := securityTestEngine(t)
	cookiesA := loginOK(t, engine)
	cookiesB := loginOK(t, engine)

	// A mutating API call is audited with the acting user.
	if rec := postJSON(engine, "/panel/api/clients/add", `{}`, cookiesA); rec.Code != 200 {
		t.Fatalf("clients/add = %d %s", rec.Code, rec.Body.String())
	}

	// Sessions list: two rows, exactly one flagged current (caller's).
	rec := getReq(engine, "/panel/api/security/sessions", cookiesA)
	var env struct {
		Success bool `json:"success"`
		Obj     []struct {
			Id      int64  `json:"id"`
			IP      string `json:"ip"`
			Current bool   `json:"current"`
		} `json:"obj"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || !env.Success {
		t.Fatalf("sessions list: err=%v body=%s", err, rec.Body.String())
	}
	if len(env.Obj) != 2 {
		t.Fatalf("sessions = %d, want 2", len(env.Obj))
	}
	var otherID int64
	currents := 0
	for _, s := range env.Obj {
		if s.Current {
			currents++
		} else {
			otherID = s.Id
		}
		if s.IP != "198.51.100.23" {
			t.Errorf("session ip = %q", s.IP)
		}
	}
	if currents != 1 || otherID == 0 {
		t.Fatalf("current flags = %d otherID=%d", currents, otherID)
	}

	// Kick the other session: its cookie stops working, caller's lives.
	rec = postJSON(engine, "/panel/api/security/sessions/kick/"+strconv.FormatInt(otherID, 10), `{}`, cookiesA)
	if !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("kick failed: %s", rec.Body.String())
	}
	if rec := getReq(engine, "/panel/api/security/sessions", cookiesB); rec.Code != http.StatusUnauthorized {
		t.Fatalf("kicked session still works: %d", rec.Code)
	}
	if rec := getReq(engine, "/panel/api/security/sessions", cookiesA); rec.Code != 200 {
		t.Fatalf("caller session broke after kick: %d", rec.Code)
	}

	// Audit list: filter + pagination.
	rec = getReq(engine, "/panel/api/security/audit?action=client.*&page=1&pageSize=10", cookiesA)
	var auditEnv struct {
		Obj struct {
			Total int64 `json:"total"`
			Items []struct {
				Action   string `json:"action"`
				Username string `json:"username"`
			} `json:"items"`
		} `json:"obj"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &auditEnv); err != nil {
		t.Fatal(err)
	}
	if auditEnv.Obj.Total != 1 || auditEnv.Obj.Items[0].Action != "client.create" ||
		auditEnv.Obj.Items[0].Username != "admin" {
		t.Fatalf("audit filter = %+v", auditEnv.Obj)
	}
	// login.success + session.kick were recorded too.
	for _, action := range []string{"login.success", "session.kick"} {
		page, _ := service.ListAuditLogs(service.AuditLogFilter{Action: action})
		if page.Total < 1 {
			t.Errorf("no audit rows for %s", action)
		}
	}

	// Limiter status endpoint responds with the policy.
	rec = getReq(engine, "/panel/api/security/loginLimiter", cookiesA)
	if !strings.Contains(rec.Body.String(), `"maxFailures":5`) {
		t.Fatalf("limiter status body = %s", rec.Body.String())
	}

	// Retention cap: seed past the cap, one more record prunes to it.
	// (Direct inserts bypass RecordAuditLog's throttle; force a prune by
	// recording until a multiple-of-50 id lands.)
	db := database.GetDB()
	now := time.Now().Unix()
	seed := make([]model.AuditLog, service.AuditMaxRows+60)
	for i := range seed {
		seed[i] = model.AuditLog{Action: "seed", CreatedAt: now}
	}
	if err := db.CreateInBatches(seed, 500).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		service.RecordAuditLog(model.AuditLog{Action: "seed.trigger"})
		var n int64
		db.Model(&model.AuditLog{}).Count(&n)
		if n <= service.AuditMaxRows {
			break
		}
		if i == 59 {
			t.Fatalf("audit rows = %d, retention cap %d not enforced", n, service.AuditMaxRows)
		}
	}
}
