package middleware

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func TestAuditMiddlewareRecordsMutationsOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	engine := gin.New()
	api := engine.Group("/panel/api")
	api.Use(AuditMiddleware(func(c *gin.Context) string { return "198.51.100.3" }))
	api.POST("/clients/add", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	api.POST("/clients/del/:email", func(c *gin.Context) {
		// Panel-style failure: HTTP 200 with success:false.
		c.JSON(http.StatusOK, gin.H{"success": false, "msg": "nope"})
	})
	api.POST("/clients/onlines", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	api.GET("/inbounds/list", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	api.GET("/server/getDb", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/octet-stream", []byte("db"))
	})
	api.POST("/setting/update", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/panel/api/clients/add"},
		{http.MethodPost, "/panel/api/clients/del/alice@example.com"},
		{http.MethodPost, "/panel/api/clients/onlines"},
		{http.MethodGet, "/panel/api/inbounds/list"},
		{http.MethodGet, "/panel/api/server/getDb"},
		{http.MethodPost, "/panel/api/setting/update"},
	} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(req.method, req.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d", req.method, req.path, rec.Code)
		}
	}

	var rows []model.AuditLog
	if err := database.GetDB().Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("audit rows = %d, want 4 (onlines + list skipped): %+v", len(rows), rows)
	}
	want := []struct {
		action, target string
		success        bool
	}{
		{"client.create", "", true},
		{"client.delete", "email=alice@example.com", false},
		{"backup.export", "database", true},
		{"setting.update", "", true},
	}
	for i, w := range want {
		if rows[i].Action != w.action || rows[i].Target != w.target || rows[i].Success != w.success {
			t.Errorf("row %d = %q %q success=%v, want %q %q %v",
				i, rows[i].Action, rows[i].Target, rows[i].Success, w.action, w.target, w.success)
		}
		if rows[i].IP != "198.51.100.3" {
			t.Errorf("row %d ip = %q", i, rows[i].IP)
		}
	}
}
