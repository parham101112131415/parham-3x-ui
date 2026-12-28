package sub

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const gib = int64(1024 * 1024 * 1024)

func liveCtx(stats xray.ClientTraffic) subPlaceholderData {
	return subPlaceholderData{
		SubID:   "sub-123",
		Context: remarkContext{client: model.Client{Email: "ali", SubID: "sub-123", Enable: stats.Enable}, stats: stats},
		HasCtx:  true,
	}
}

func TestRenderLiveAnnouncePlaceholders(t *testing.T) {
	expiry := time.Now().Add(10*24*time.Hour + 12*time.Hour).UnixMilli()
	data := liveCtx(xray.ClientTraffic{
		Enable: true, Up: 5 * gib, Down: 20 * gib, Total: 50 * gib, ExpiryTime: expiry,
	})
	tmpl := "📊 {{TRAFFIC_LEFT}} left of {{TRAFFIC_TOTAL}} ({{TRAFFIC_USED}} used, {{PERCENT_USED}})\n⏳ {{DAYS_LEFT}} days · expires {{EXPIRE_DATE}} · {{STATUS}} {{STATUS_EMOJI}}"
	got := renderSubPlaceholders(tmpl, data)
	wantDate := time.UnixMilli(expiry).In(time.Local).Format("2006-01-02")
	want := "📊 25.00GB left of 50.00GB (25.00GB used, 50.0%)\n⏳ 10 days · expires " + wantDate + " · active ✅"
	if got != want {
		t.Fatalf("renderSubPlaceholders() =\n%q\nwant\n%q", got, want)
	}
}

func TestRenderLiveAnnounceStatuses(t *testing.T) {
	now := time.Now().UnixMilli()
	cases := []struct {
		name  string
		stats xray.ClientTraffic
		want  string
	}{
		{"active", xray.ClientTraffic{Enable: true, Total: 50 * gib, ExpiryTime: now + 86400000}, "active"},
		{"expired", xray.ClientTraffic{Enable: true, Total: 50 * gib, ExpiryTime: now - 86400000}, "expired"},
		{"depleted", xray.ClientTraffic{Enable: true, Up: 50 * gib, Total: 50 * gib}, "depleted"},
		{"disabled", xray.ClientTraffic{Enable: false, Total: 50 * gib}, "disabled"},
		{"disabled wins over expired", xray.ClientTraffic{Enable: false, ExpiryTime: now - 86400000}, "disabled"},
	}
	for _, c := range cases {
		if got := renderSubPlaceholders("{{STATUS}}", liveCtx(c.stats)); got != c.want {
			t.Errorf("%s: STATUS = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRenderLiveAnnounceUnlimited(t *testing.T) {
	data := liveCtx(xray.ClientTraffic{Enable: true, Up: gib, Down: gib})
	got := renderSubPlaceholders("left={{TRAFFIC_LEFT}} total={{TRAFFIC_TOTAL}} days={{DAYS_LEFT}} pct=[{{PERCENT_USED}}] expire=[{{EXPIRE_DATE}}]", data)
	want := "left=∞ total=∞ days=∞ pct=[] expire=[]"
	if got != want {
		t.Fatalf("unlimited = %q, want %q", got, want)
	}
}

// The announcement is computed from live DB state at fetch time: traffic
// rows aggregated across every client record sharing the subId, matching
// Subscription-Userinfo. Multiline text must survive the base64 Announce
// header (Happ/V2Box), and Support-Url must carry the configured link.
func TestLiveAnnounceAndSupportHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initSubDB(t)
	seedInfoEndpointSub(t, "live-sub", "live@x")
	db := database.GetDB()
	expiry := time.Now().Add(30 * 24 * time.Hour).UnixMilli()
	if err := db.Model(&model.ClientRecord{}).Where("sub_id = ?", "live-sub").
		Updates(map[string]any{"total_gb": 100 * gib, "expiry_time": expiry}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&xray.ClientTraffic{
		Email: "live@x", Enable: true, Up: 10 * gib, Down: 30 * gib,
		Total: 100 * gib, ExpiryTime: expiry,
	}).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	NewSUBController(router.Group("/"),
		WithSUBAnnounce("سلام {{EMAIL}} 👋\n📊 باقی‌مانده: {{TRAFFIC_LEFT}} از {{TRAFFIC_TOTAL}} ({{PERCENT_USED}})\n⏳ {{DAYS_LEFT}} روز تا {{EXPIRE_DATE}} — {{STATUS}}"),
		WithSUBSupportURL("https://t.me/par1234mehr"),
	)
	for _, ua := range []string{"Happ/3.22.0 (Android)", "V2Box/1.0"} {
		req := httptest.NewRequest(http.MethodGet, "/sub/live-sub", nil)
		req.Host = "sub.example.com"
		req.Header.Set("User-Agent", ua)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body=%s", ua, resp.Code, resp.Body.String())
		}
		if got := resp.Header().Get("Support-Url"); got != "https://t.me/par1234mehr" {
			t.Errorf("%s: Support-Url = %q", ua, got)
		}
		announce := resp.Header().Get("Announce")
		raw, ok := strings.CutPrefix(announce, "base64:")
		if !ok {
			t.Fatalf("%s: Announce header = %q, want base64: prefix", ua, announce)
		}
		decoded, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			t.Fatalf("%s: decode Announce: %v", ua, err)
		}
		wantDate := time.UnixMilli(expiry).In(time.Local).Format("2006-01-02")
		want := "سلام live@x 👋\n📊 باقی‌مانده: 60.00GB از 100.00GB (40.0%)\n⏳ 30 روز تا " + wantDate + " — active"
		if string(decoded) != want {
			t.Errorf("%s: Announce =\n%q\nwant\n%q", ua, decoded, want)
		}
	}
}

// A fresh client with no traffic row yet still gets real limits in the
// announcement (synthesized from the client record), not ∞.
func TestLiveAnnounceSynthesizesLimitsWithoutTrafficRow(t *testing.T) {
	initSubDB(t)
	db := database.GetDB()
	expiry := time.Now().Add(15 * 24 * time.Hour).UnixMilli()
	rec := model.ClientRecord{
		Email: "fresh@x", SubID: "fresh-sub", UUID: "u1", Enable: true,
		TotalGB: 20 * gib, ExpiryTime: expiry,
	}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	a := &SUBController{subAnnounce: "{{TRAFFIC_LEFT}}/{{TRAFFIC_TOTAL}} {{DAYS_LEFT}}d {{STATUS}}"}
	metadata := a.metadataForSubRequest(func() *SubService { return &SubService{} }, "fresh-sub", "")
	if metadata.Announce != "20.00GB/20.00GB 15d active" {
		t.Fatalf("Announce = %q, want %q", metadata.Announce, "20.00GB/20.00GB 15d active")
	}
}
