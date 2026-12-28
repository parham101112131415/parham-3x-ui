package service

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func TestDailyStatsSnapshotDeltaResetAndCSV(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	if err := db.Create(&xray.ClientTraffic{Email: "alice", Enable: true, Up: 1000, Down: 2000}).Error; err != nil {
		t.Fatal(err)
	}
	svc := &DailyStatsService{}
	day1 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
	day2 := day1.AddDate(0, 0, 1)
	day3 := day1.AddDate(0, 0, 2)

	// First snapshot: baseline only, delta 0.
	if err := svc.SnapshotDailyTraffic(day1); err != nil {
		t.Fatal(err)
	}
	// Day 2: +500/+700; re-snapshot same day grows the delta, not doubles it.
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "alice").
		Updates(map[string]any{"up": 1500, "down": 2700}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.SnapshotDailyTraffic(day2); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "alice").
		Updates(map[string]any{"up": 1600, "down": 2700}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.SnapshotDailyTraffic(day2); err != nil {
		t.Fatal(err)
	}
	// Day 3: counter reset, then 300/100 accrued.
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "alice").
		Updates(map[string]any{"up": 300, "down": 100}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.SnapshotDailyTraffic(day3); err != nil {
		t.Fatal(err)
	}

	stats, err := svc.GetDailyStats(3, 10, day3)
	if err != nil {
		t.Fatal(err)
	}
	want := []DailyTotal{
		{Date: "2026-12-27", Up: 0, Down: 0, Total: 0},
		{Date: "2026-12-28", Up: 600, Down: 700, Total: 1300},
		{Date: "2026-12-29", Up: 300, Down: 100, Total: 400},
	}
	if len(stats.Days) != 3 {
		t.Fatalf("days = %+v", stats.Days)
	}
	for i, w := range want {
		if stats.Days[i] != w {
			t.Errorf("day %d = %+v, want %+v", i, stats.Days[i], w)
		}
	}
	if len(stats.TopClients) != 1 || stats.TopClients[0].Email != "alice" || stats.TopClients[0].Total != 1700 {
		t.Errorf("top = %+v", stats.TopClients)
	}
	var buf bytes.Buffer
	if err := svc.WriteDailyStatsCSV(&buf, 3, day3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "2026-12-28,alice,600,700,1300") {
		t.Errorf("csv missing day2 row:\n%s", buf.String())
	}
}

const presetTemplateFixture = `{
  "api": {"tag": "api", "services": ["HandlerService"]},
  "inbounds": [{"tag": "api", "port": 62789, "protocol": "tunnel"}],
  "outbounds": [
    {"tag": "direct", "protocol": "freedom", "settings": {}},
    {"tag": "proxy-out", "protocol": "vless", "settings": {"address": "example.com"}}
  ],
  "routing": {"domainStrategy": "AsIs", "rules": [
    {"type": "field", "inboundTag": ["api"], "outboundTag": "api"},
    {"type": "field", "domain": ["domain:example.org"], "outboundTag": "proxy-out"},
    {"type": "field", "outboundTag": "proxy-out"}
  ]}
}`

func presetRules(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var cfg struct {
		Routing struct {
			Rules []map[string]any `json:"rules"`
		} `json:"routing"`
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Routing.Rules
}

func TestRoutingPresetsApplyIdempotentRemove(t *testing.T) {
	def, err := routingPresetByName("iran-direct")
	if err != nil {
		t.Fatal(err)
	}
	applied, err := applyRoutingPreset(presetTemplateFixture, def)
	if err != nil {
		t.Fatal(err)
	}
	rules := presetRules(t, applied)
	// api + 2 preset + 2 user rules; preset sits right after api.
	if len(rules) != 5 {
		t.Fatalf("rules = %v", rules)
	}
	if rules[1]["ruleTag"] != "parham-preset:iran-direct:ip" || rules[2]["ruleTag"] != "parham-preset:iran-direct:domain" {
		t.Fatalf("preset rules not after api rule: %v", rules)
	}
	if rules[3]["outboundTag"] != "proxy-out" || rules[4]["outboundTag"] != "proxy-out" {
		t.Fatalf("user rules disturbed: %v", rules)
	}
	// Idempotent: applying again changes nothing structurally.
	again, err := applyRoutingPreset(applied, def)
	if err != nil {
		t.Fatal(err)
	}
	if got := presetRules(t, again); len(got) != 5 {
		t.Fatalf("second apply duplicated rules: %v", got)
	}
	// Ads + adult share the blocked outbound, created once.
	ads, _ := routingPresetByName("ads-block")
	adult, _ := routingPresetByName("adult-block")
	applied, err = applyRoutingPreset(again, ads)
	if err != nil {
		t.Fatal(err)
	}
	applied, err = applyRoutingPreset(applied, adult)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(applied), &cfg); err != nil {
		t.Fatal(err)
	}
	blocked := 0
	for _, ob := range cfg.Outbounds {
		if ob["tag"] == "blocked" {
			blocked++
		}
	}
	if blocked != 1 {
		t.Fatalf("blocked outbound count = %d", blocked)
	}
	state, err := appliedRoutingPresets(applied)
	if err != nil {
		t.Fatal(err)
	}
	if !state["iran-direct"] || !state["ads-block"] || !state["adult-block"] {
		t.Fatalf("applied state = %v", state)
	}
	// Remove iran-direct only; user rules and other presets stay.
	removed, err := removeRoutingPreset(applied, "iran-direct")
	if err != nil {
		t.Fatal(err)
	}
	rules = presetRules(t, removed)
	if len(rules) != 5 { // api + ads + adult + 2 user
		t.Fatalf("after remove rules = %v", rules)
	}
	for _, r := range rules {
		if tag, _ := r["ruleTag"].(string); strings.HasPrefix(tag, "parham-preset:iran-direct") {
			t.Fatalf("iran-direct rule survived remove: %v", r)
		}
	}
	if _, err := routingPresetByName("nope"); err == nil {
		t.Fatal("unknown preset accepted")
	}
}

func TestLiveConnectionsListFromOnlineAPI(t *testing.T) {
	svc := &LiveConnectionService{
		onlineUsers: func() ([]xray.OnlineUser, bool, error) {
			return []xray.OnlineUser{
				{Email: "bob", IPs: []xray.OnlineIP{{IP: "1.2.3.4", LastSeen: 100}}},
				{Email: "alice", IPs: []xray.OnlineIP{{IP: "5.6.7.8", LastSeen: 200}, {IP: "5.6.7.9", LastSeen: 201}}},
			}, true, nil
		},
		geoLookup: func(ip string) *IpGeoInfo {
			if ip == "1.2.3.4" {
				return &IpGeoInfo{City: "Tehran", Country: "Iran"}
			}
			return nil
		},
	}
	out, err := svc.ListLiveConnections()
	if err != nil {
		t.Fatal(err)
	}
	if out.Source != "xray-api" || len(out.Connections) != 2 || out.Connections[0].Email != "alice" {
		t.Fatalf("out = %+v", out)
	}
	if geo := out.Connections[1].IPs[0].Geo; geo == nil || geo.City != "Tehran" {
		t.Fatalf("geo missing: %+v", out.Connections[1])
	}
	if _, err := svc.DisconnectClient(""); err == nil {
		t.Fatal("empty email disconnect accepted")
	}
}
