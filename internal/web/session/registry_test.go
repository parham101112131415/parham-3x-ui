package session

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func registryTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	engine := gin.New()
	engine.Use(sessions.Sessions(sessionCookieName,
		cookie.NewStore([]byte("registry-test-secret-0123456789"))))
	engine.GET("/login", func(c *gin.Context) {
		var u model.User
		if err := database.GetDB().First(&u).Error; err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Set("remote_ip", "203.0.113.7")
		if err := SetLoginUser(c, &u); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusOK)
	})
	engine.GET("/whoami", func(c *gin.Context) {
		if u := GetLoginUser(c); u != nil {
			c.String(http.StatusOK, u.Username)
			return
		}
		c.Status(http.StatusUnauthorized)
	})
	engine.GET("/logout", func(c *gin.Context) {
		_ = ClearSession(c)
		c.Status(http.StatusOK)
	})
	return engine
}

func doReq(engine *gin.Engine, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "203.0.113.7:12345"
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 14; SM-S918B) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36")
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestSessionRegistryLoginKickAndLogout(t *testing.T) {
	engine := registryTestEngine(t)

	// Two logins = two registry rows with parsed device/browser/OS.
	rec1 := doReq(engine, "/login", nil)
	rec2 := doReq(engine, "/login", nil)
	if rec1.Code != 200 || rec2.Code != 200 {
		t.Fatalf("login codes %d/%d", rec1.Code, rec2.Code)
	}
	cookies1, cookies2 := rec1.Result().Cookies(), rec2.Result().Cookies()
	if got := doReq(engine, "/whoami", cookies1).Code; got != 200 {
		t.Fatalf("whoami after login = %d, want 200", got)
	}
	var rows []model.PanelSession
	if err := database.GetDB().Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("registry rows = %d, want 2", len(rows))
	}
	if rows[0].Device != "SM-S918B" || rows[0].Browser != "Chrome" || rows[0].OS != "Android 14" {
		t.Fatalf("UA parse = %q/%q/%q", rows[0].Device, rows[0].Browser, rows[0].OS)
	}
	if rows[0].IP != "203.0.113.7" || rows[0].SessionHash == "" || len(rows[0].SessionHash) != 64 {
		t.Fatalf("row ip/hash = %q/%q", rows[0].IP, rows[0].SessionHash)
	}

	// Kick session 1: its cookie dies, session 2 keeps working.
	if err := database.GetDB().Model(&model.PanelSession{}).
		Where("id = ?", rows[0].Id).Update("revoked_at", rows[0].LoginAt+1).Error; err != nil {
		t.Fatal(err)
	}
	if got := doReq(engine, "/whoami", cookies1).Code; got != http.StatusUnauthorized {
		t.Fatalf("whoami after kick = %d, want 401", got)
	}
	if got := doReq(engine, "/whoami", cookies2).Code; got != 200 {
		t.Fatalf("other session after kick = %d, want 200", got)
	}

	// Logout revokes its own row.
	doReq(engine, "/logout", cookies2)
	var row2 model.PanelSession
	database.GetDB().First(&row2, rows[1].Id)
	if row2.RevokedAt == 0 {
		t.Fatal("logout did not revoke the registry row")
	}
	if got := doReq(engine, "/whoami", cookies2).Code; got != http.StatusUnauthorized {
		t.Fatalf("whoami after logout = %d, want 401", got)
	}
}

func TestParseUserAgent(t *testing.T) {
	cases := []struct{ ua, device, browser, os string }{
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Mobile/15E148 Safari/604.1",
			"iPhone", "Safari", "iOS 17.2"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36 Edg/120.0",
			"PC", "Edge", "Windows 10/11"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15",
			"Mac", "Safari", "macOS 10.15.7"},
		{"curl/8.0", "", "", ""},
		{"", "", "", ""},
	}
	for _, tc := range cases {
		d, b, o := ParseUserAgent(tc.ua)
		if d != tc.device || b != tc.browser || o != tc.os {
			t.Errorf("ParseUserAgent(%q) = %q/%q/%q, want %q/%q/%q",
				tc.ua, d, b, o, tc.device, tc.browser, tc.os)
		}
	}
}

func TestLookupIPGeoSkipsPrivateAndUsesCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	if geo := lookupIPGeo("192.168.1.5"); geo != nil {
		t.Fatalf("private IP geo = %+v, want nil", geo)
	}
	if geo := lookupIPGeo("not-an-ip"); geo != nil {
		t.Fatalf("invalid IP geo = %+v, want nil", geo)
	}
	// Cached row with ISP is served without any network call: point the
	// provider at a dead address and still expect the cached answer.
	old := ipGeoEndpoint
	ipGeoEndpoint = "http://127.0.0.1:1/%s"
	defer func() { ipGeoEndpoint = old }()
	row := model.IpGeoCache{IP: "8.8.8.8", City: "Tehran", Country: "Iran",
		ISP: "Example ISP", Found: true, UpdatedAt: time.Now().Unix()}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	geo := lookupIPGeo("8.8.8.8")
	if geo == nil || !geo.Found || geo.City != "Tehran" || geo.ISP != "Example ISP" {
		t.Fatalf("cached geo = %+v", geo)
	}
	// Offline + no cache fails gracefully (nil, no hang beyond timeout).
	if geo := lookupIPGeo("1.1.1.1"); geo != nil {
		t.Fatalf("offline geo = %+v, want nil", geo)
	}
}
