package sub

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// A custom subscription path serves generated links, and the legacy /sub/
// path keeps serving the same subscription so already-issued links survive
// the change.
func TestCustomSubPathKeepsLegacyAlias(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initSubDB(t)
	seedInfoEndpointSub(t, "alias-sub", "alias@x")

	for _, custom := range []string{"/s/", "/parham/", "parham"} {
		router := gin.New()
		NewSUBController(router.Group("/"), WithSUBPath(custom))
		for _, path := range []string{"/s/alias-sub", "/parham/alias-sub", "/sub/alias-sub"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = "sub.example.com"
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			// Only the configured path and the legacy alias serve; the
			// other custom spelling must 404.
			want := http.StatusNotFound
			if path == "/sub/alias-sub" || (custom != "/s/" && path == "/parham/alias-sub") || (custom == "/s/" && path == "/s/alias-sub") {
				want = http.StatusOK
			}
			if resp.Code != want {
				t.Errorf("custom=%q GET %s = %d, want %d", custom, path, resp.Code, want)
			}
		}
	}
}

// Default path registers once (no duplicate-route panic) and still serves.
func TestDefaultSubPathServes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initSubDB(t)
	seedInfoEndpointSub(t, "def-sub", "def@x")
	router := gin.New()
	NewSUBController(router.Group("/"))
	req := httptest.NewRequest(http.MethodGet, "/sub/def-sub", nil)
	req.Host = "sub.example.com"
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /sub/def-sub = %d, want 200; body=%s", resp.Code, resp.Body.String())
	}
}

// If the operator pointed the JSON path at /sub/, the legacy alias yields
// instead of panicking on duplicate route registration.
func TestLegacyAliasYieldsToJSONPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initSubDB(t)
	seedInfoEndpointSub(t, "yield-sub", "yield@x")
	router := gin.New()
	NewSUBController(router.Group("/"),
		WithSUBPath("/parham/"),
		WithSUBJsonEnabled(true),
		WithSUBJsonPath("/sub/"),
	)
	req := httptest.NewRequest(http.MethodGet, "/parham/yield-sub", nil)
	req.Host = "sub.example.com"
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /parham/yield-sub = %d, want 200", resp.Code)
	}
}
