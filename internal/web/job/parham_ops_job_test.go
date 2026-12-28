package job

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func TestClientWarnJobDedupeAndRearm(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	now := time.Now()
	clients := []xray.ClientTraffic{
		{Email: "expiring", Enable: true, ExpiryTime: now.Add(48 * time.Hour).UnixMilli()},
		{Email: "heavy", Enable: true, Up: 95, Down: 0, Total: 100},
		{Email: "fine", Enable: true, Up: 10, Total: 100, ExpiryTime: now.Add(30 * 24 * time.Hour).UnixMilli()},
		{Email: "disabled", Enable: false, ExpiryTime: now.Add(time.Hour).UnixMilli()},
	}
	if err := db.Create(&clients).Error; err != nil {
		t.Fatal(err)
	}
	var sent []string
	j := &ClientWarnJob{notify: func(m string) { sent = append(sent, m) }, now: func() time.Time { return now }}
	j.Run()
	if len(sent) != 2 {
		t.Fatalf("sent %d messages, want 2: %v", len(sent), sent)
	}
	j.Run()
	if len(sent) != 2 {
		t.Fatalf("second run re-warned: %v", sent)
	}
	// Renew the expiring client far out: re-arms, then a new near expiry warns again.
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "expiring").
		Update("expiry_time", now.Add(60*24*time.Hour).UnixMilli()).Error; err != nil {
		t.Fatal(err)
	}
	j.Run()
	if len(sent) != 2 {
		t.Fatalf("renewed client warned: %v", sent)
	}
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "expiring").
		Update("expiry_time", now.Add(24*time.Hour).UnixMilli()).Error; err != nil {
		t.Fatal(err)
	}
	j.Run()
	if len(sent) != 3 || !strings.Contains(sent[2], "expiring") {
		t.Fatalf("re-armed expiry did not warn again: %v", sent)
	}
}

func TestInboundQuotaJobDisablesAndNotifiesOnce(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	ib := model.Inbound{Remark: "quota-ib", Tag: "in-quota", Protocol: model.VLESS,
		Port: 44301, Enable: true, Up: 60, Down: 50, Total: 100, Settings: `{"clients":[]}`}
	if err := db.Create(&ib).Error; err != nil {
		t.Fatal(err)
	}
	under := model.Inbound{Remark: "under", Tag: "in-under", Protocol: model.VLESS,
		Port: 44302, Enable: true, Up: 10, Total: 100, Settings: `{"clients":[]}`}
	if err := db.Create(&under).Error; err != nil {
		t.Fatal(err)
	}
	var sent []string
	j := &InboundQuotaJob{notify: func(m string) { sent = append(sent, m) }}
	j.Run()
	var got model.Inbound
	if err := db.First(&got, ib.Id).Error; err != nil {
		t.Fatal(err)
	}
	if got.Enable {
		t.Fatal("over-quota inbound still enabled")
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "quota-ib") {
		t.Fatalf("sent = %v, want one quota notice", sent)
	}
	j.Run()
	if len(sent) != 1 {
		t.Fatalf("second run re-notified: %v", sent)
	}
	// Traffic reset + re-enable re-arms; hitting quota again notifies again.
	if err := db.Model(&model.Inbound{}).Where("id = ?", ib.Id).
		Updates(map[string]any{"up": 0, "down": 0, "enable": true}).Error; err != nil {
		t.Fatal(err)
	}
	j.Run()
	if len(sent) != 1 {
		t.Fatalf("under-quota run notified: %v", sent)
	}
	if err := db.Model(&model.Inbound{}).Where("id = ?", ib.Id).Update("up", 200).Error; err != nil {
		t.Fatal(err)
	}
	j.Run()
	if len(sent) != 2 {
		t.Fatalf("second quota hit did not notify: %v", sent)
	}
}

func TestScheduledXrayRestartJob(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	svc := &service.SettingService{}
	if err := svc.SetXrayDailyRestartTime("25:99"); err == nil {
		t.Fatal("invalid restart time accepted")
	}
	if err := svc.SetXrayDailyRestartTime("04:30"); err != nil {
		t.Fatal(err)
	}
	restarts := 0
	at := time.Date(2026, 12, 29, 4, 30, 0, 0, time.Local)
	j := &ScheduledXrayRestartJob{
		restart: func() error { restarts++; return nil },
		now:     func() time.Time { return at },
	}
	j.Run()
	j.Run() // same minute again: deduped
	if restarts != 1 {
		t.Fatalf("restarts = %d, want 1", restarts)
	}
	at = at.Add(24 * time.Hour)
	j.Run()
	if restarts != 2 {
		t.Fatalf("restarts next day = %d, want 2", restarts)
	}
	at = at.Add(time.Hour) // 05:30, not the target
	j.Run()
	if restarts != 2 {
		t.Fatalf("restarted outside target minute: %d", restarts)
	}
	if err := svc.SetXrayDailyRestartTime(""); err != nil {
		t.Fatal(err)
	}
	at = time.Date(2026, 12, 31, 4, 30, 0, 0, time.Local)
	j.Run()
	if restarts != 2 {
		t.Fatalf("restarted while schedule off: %d", restarts)
	}
}
