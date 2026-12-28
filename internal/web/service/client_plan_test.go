package service

import (
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

const gib = 1024 * 1024 * 1024

func TestPlanCRUDAndValidation(t *testing.T) {
	setupBulkDB(t)
	plans := &PlanService{}

	if err := plans.CreatePlan(&model.Plan{Name: "  ", TotalGB: gib, DurationDays: 30}); err == nil {
		t.Fatal("empty plan name accepted")
	}
	if err := plans.CreatePlan(&model.Plan{Name: "neg", TotalGB: -1}); err == nil {
		t.Fatal("negative totalGB accepted")
	}
	plan := &model.Plan{Name: "50GB/30d", TotalGB: 50 * gib, DurationDays: 30, Price: 100000}
	if err := plans.CreatePlan(plan); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	if plan.Id == 0 {
		t.Fatal("plan id not assigned")
	}
	if err := plans.CreatePlan(&model.Plan{Name: "50GB/30d"}); err == nil {
		t.Fatal("duplicate plan name accepted")
	}
	rows, err := plans.ListPlans()
	if err != nil || len(rows) != 1 || rows[0].Price != 100000 {
		t.Fatalf("ListPlans = %+v, %v", rows, err)
	}
	if err := plans.UpdatePlan(plan.Id, &model.Plan{Name: "60GB/30d", TotalGB: 60 * gib, DurationDays: 30}); err != nil {
		t.Fatalf("UpdatePlan: %v", err)
	}
	got, err := plans.GetPlan(plan.Id)
	if err != nil || got.Name != "60GB/30d" || got.TotalGB != 60*gib {
		t.Fatalf("GetPlan after update = %+v, %v", got, err)
	}
	if err := plans.DeletePlan(plan.Id); err != nil {
		t.Fatalf("DeletePlan: %v", err)
	}
	if _, err := plans.GetPlan(plan.Id); err == nil {
		t.Fatal("deleted plan still readable")
	}
}

// Item 10 + 17: subId defaults to email; planId on create stamps quota and
// an end-of-day expiry.
func TestCreateDefaultsSubIdToEmailAndAppliesPlan(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24101, model.VLESS, `{"clients":[]}`)

	plan := &model.Plan{Name: "p1", TotalGB: 10 * gib, DurationDays: 30}
	if err := (&PlanService{}).CreatePlan(plan); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	if _, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "ali", Enable: true},
		InboundIds: []int{ib.Id},
		PlanId:     plan.Id,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	rec := lookupClientRecord(t, "ali")
	if rec.SubID != "ali" {
		t.Fatalf("subId = %q, want email default %q", rec.SubID, "ali")
	}
	if rec.TotalGB != 10*gib {
		t.Fatalf("totalGB = %d, want %d", rec.TotalGB, 10*gib)
	}
	expiry := time.UnixMilli(rec.ExpiryTime).In(time.Local)
	if expiry.Hour() != 23 || expiry.Minute() != 59 {
		t.Fatalf("expiry = %v, want end of day 23:59", expiry)
	}
	wantDay := time.Now().In(time.Local).AddDate(0, 0, 30)
	if expiry.Year() != wantDay.Year() || expiry.YearDay() != wantDay.YearDay() {
		t.Fatalf("expiry day = %v, want %v", expiry, wantDay)
	}
	if rec.UUID == "" {
		t.Fatal("uuid not minted")
	}
}

// Item 17 renew: extend adds on top of remaining time and revives an expired
// client for a full duration; fromNow resets the clock.
func TestApplyPlanExtendAndRevive(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24102, model.VLESS, `{"clients":[]}`)
	plan := &model.Plan{Name: "p2", TotalGB: 20 * gib, DurationDays: 30}
	if err := (&PlanService{}).CreatePlan(plan); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}

	// Expired 10 days ago, disabled: extend must revive for ~30 days.
	past := time.Now().AddDate(0, 0, -10).UnixMilli()
	if _, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "expired", Enable: false, TotalGB: gib, ExpiryTime: past},
		InboundIds: []int{ib.Id},
	}); err != nil {
		t.Fatalf("Create expired: %v", err)
	}
	res, _, err := svc.ApplyPlanByEmail(inboundSvc, "expired", plan.Id, PlanApplyExtend, false)
	if err != nil {
		t.Fatalf("ApplyPlan extend: %v", err)
	}
	if res.TotalGB != 20*gib {
		t.Fatalf("totalGB = %d, want plan quota", res.TotalGB)
	}
	if res.ExpiryTime <= time.Now().AddDate(0, 0, 29).UnixMilli() {
		t.Fatalf("revived expiry %v not ~30d out", time.UnixMilli(res.ExpiryTime))
	}
	rec := lookupClientRecord(t, "expired")
	if !rec.Enable {
		t.Fatal("renewed client not re-enabled")
	}

	// Still-valid client: extend stacks on the remaining time.
	before := rec.ExpiryTime
	res, _, err = svc.ApplyPlanByEmail(inboundSvc, "expired", plan.Id, PlanApplyExtend, false)
	if err != nil {
		t.Fatalf("ApplyPlan extend again: %v", err)
	}
	if diff := res.ExpiryTime - before; diff < 29*24*3600*1000 || diff > 31*24*3600*1000 {
		t.Fatalf("extend diff = %dms, want ~30d stacked", diff)
	}
	stacked := res.ExpiryTime
	// fromNow ignores the stacked remainder.
	res, _, err = svc.ApplyPlanByEmail(inboundSvc, "expired", plan.Id, PlanApplyFromNow, false)
	if err != nil {
		t.Fatalf("ApplyPlan fromNow: %v", err)
	}
	if res.ExpiryTime >= stacked {
		t.Fatalf("fromNow expiry %v should be before stacked %v",
			time.UnixMilli(res.ExpiryTime), time.UnixMilli(stacked))
	}
	if _, _, err := svc.ApplyPlanByEmail(inboundSvc, "expired", plan.Id, "bogus", false); err == nil {
		t.Fatal("bogus mode accepted")
	}
}

// Item 20: bulk renew by group and by all, reusing BulkAdjust skip rules.
func TestBulkRenewGroupAndAll(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24103, model.VLESS, `{"clients":[]}`)
	expiry := time.Now().AddDate(0, 0, 10).UnixMilli()
	for _, c := range []model.Client{
		{Email: "g1", Enable: true, Group: "paid", TotalGB: 5 * gib, ExpiryTime: expiry},
		{Email: "g2", Enable: true, Group: "paid", TotalGB: 5 * gib, ExpiryTime: expiry},
		{Email: "solo", Enable: true, TotalGB: 5 * gib, ExpiryTime: expiry},
		{Email: "unlim", Enable: true, Group: "paid"},
	} {
		if _, err := svc.Create(inboundSvc, &ClientCreatePayload{Client: c, InboundIds: []int{ib.Id}}); err != nil {
			t.Fatalf("Create %s: %v", c.Email, err)
		}
	}
	if err := database.GetDB().Create(&model.ClientGroup{Name: "paid"}).Error; err != nil {
		t.Fatalf("seed group: %v", err)
	}

	res, _, err := svc.BulkRenew(inboundSvc, BulkRenewRequest{Scope: "group", Group: "paid", AddDays: 30})
	if err != nil {
		t.Fatalf("BulkRenew group: %v", err)
	}
	if res.Adjusted != 2 {
		t.Fatalf("group adjusted = %d, want 2 (skipped %+v)", res.Adjusted, res.Skipped)
	}
	skippedUnlim := false
	for _, s := range res.Skipped {
		if s.Email == "unlim" && s.Reason == "unlimited expiry" {
			skippedUnlim = true
		}
	}
	if !skippedUnlim {
		t.Fatalf("unlimited client not skipped with reason: %+v", res.Skipped)
	}
	if got := lookupClientRecord(t, "g1").ExpiryTime; got <= expiry+29*24*3600*1000 {
		t.Fatalf("g1 expiry not extended: %v", time.UnixMilli(got))
	}
	if got := lookupClientRecord(t, "solo").ExpiryTime; got != expiry {
		t.Fatalf("solo expiry changed by group renew: %v", time.UnixMilli(got))
	}

	res, _, err = svc.BulkRenew(inboundSvc, BulkRenewRequest{Scope: "all", AddDays: 1})
	if err != nil {
		t.Fatalf("BulkRenew all: %v", err)
	}
	if res.Adjusted != 3 {
		t.Fatalf("all adjusted = %d, want 3", res.Adjusted)
	}
	if _, _, err := svc.BulkRenew(inboundSvc, BulkRenewRequest{Scope: "group"}); err == nil {
		t.Fatal("group scope without group name accepted")
	}
	if _, _, err := svc.BulkRenew(inboundSvc, BulkRenewRequest{Scope: "all"}); err == nil {
		t.Fatal("empty adjustment accepted")
	}
}

// Item 19: test client marker, capped expiry, cleanup deletes only due ones.
func TestTestClientLifecycle(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24104, model.VLESS, `{"clients":[]}`)

	if _, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "tester", Enable: true},
		InboundIds: []int{ib.Id},
		TestHours:  2,
	}); err != nil {
		t.Fatalf("Create test client: %v", err)
	}
	rec := lookupClientRecord(t, "tester")
	autoDeleteAt := svc.AutoDeleteAtForEmail("tester")
	if autoDeleteAt == 0 {
		t.Fatal("no autoDeleteAt marker")
	}
	if rec.ExpiryTime != autoDeleteAt {
		t.Fatalf("expiry %d not capped at autoDeleteAt %d", rec.ExpiryTime, autoDeleteAt)
	}
	if autoDeleteAt < time.Now().Add(110*time.Minute).UnixMilli() {
		t.Fatalf("autoDeleteAt %v sooner than ~2h", time.UnixMilli(autoDeleteAt))
	}

	// Not due yet: cleanup is a no-op.
	deleted, _, err := svc.CleanupExpiredTestClients(inboundSvc, time.Now().UnixMilli())
	if err != nil || len(deleted) != 0 {
		t.Fatalf("early cleanup deleted %v, err %v", deleted, err)
	}
	// Due: deleted outright, marker gone.
	deleted, needRestart, err := svc.CleanupExpiredTestClients(inboundSvc, autoDeleteAt+1)
	if err != nil || len(deleted) != 1 || deleted[0] != "tester" || !needRestart {
		t.Fatalf("cleanup = %v restart=%v err=%v", deleted, needRestart, err)
	}
	if _, err := svc.GetRecordByEmail(nil, "tester"); err == nil {
		t.Fatal("test client record survived cleanup")
	}
	if rows, _ := svc.ListTestClients(); len(rows) != 0 {
		t.Fatalf("markers left: %+v", rows)
	}
}

// Item 34: rotate changes UUID + password, preserves quota/expiry/subId and
// rewrites settings JSON.
func TestRotateClientCredentials(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24105, model.Trojan, `{"clients":[]}`)
	expiry := time.Now().AddDate(0, 0, 15).UnixMilli()
	if _, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "rot", Enable: true, TotalGB: 7 * gib, ExpiryTime: expiry, Group: "paid"},
		InboundIds: []int{ib.Id},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	before := lookupClientRecord(t, "rot")
	if before.Password == "" {
		t.Fatal("trojan password not minted at create")
	}
	res, needRestart, err := svc.RotateClientCredentials(inboundSvc, "rot")
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if !needRestart {
		t.Fatal("rotate did not flag restart")
	}
	after := lookupClientRecord(t, "rot")
	if after.UUID == before.UUID || after.UUID != res.UUID {
		t.Fatalf("uuid before=%q after=%q res=%q", before.UUID, after.UUID, res.UUID)
	}
	if after.Password == "" || after.Password == before.Password {
		t.Fatal("trojan password not rotated")
	}
	if after.TotalGB != before.TotalGB || after.ExpiryTime != before.ExpiryTime ||
		after.SubID != before.SubID || after.Group != before.Group {
		t.Fatalf("rotate changed preserved fields: before %+v after %+v", before, after)
	}
	// Settings JSON carries the new password, not the old one.
	clients, err := inboundSvc.GetClients(mustInbound(t, inboundSvc, ib.Id))
	if err != nil || len(clients) != 1 {
		t.Fatalf("GetClients = %+v, %v", clients, err)
	}
	if clients[0].Password != after.Password {
		t.Fatalf("settings password %q != record %q", clients[0].Password, after.Password)
	}
}

func mustInbound(t *testing.T, svc *InboundService, id int) *model.Inbound {
	t.Helper()
	ib, err := svc.GetInbound(id)
	if err != nil {
		t.Fatalf("GetInbound %d: %v", id, err)
	}
	return ib
}

// Item 35: bulk create from names with duplicates/existing/invalid names.
func TestBulkCreateFromNames(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24106, model.VLESS, `{"clients":[]}`)
	plan := &model.Plan{Name: "bulk", TotalGB: 30 * gib, DurationDays: 30}
	if err := (&PlanService{}).CreatePlan(plan); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	if _, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "taken", Enable: true},
		InboundIds: []int{ib.Id},
	}); err != nil {
		t.Fatalf("seed taken: %v", err)
	}

	res, _, err := svc.BulkCreateFromNames(inboundSvc, "panel.example", BulkCreateFromNamesRequest{
		Names:      []string{"sara", "reza", "sara", "taken", "bad name", "  "},
		PlanId:     plan.Id,
		InboundIds: []int{ib.Id},
		Group:      "paid",
	})
	if err != nil {
		t.Fatalf("BulkCreateFromNames: %v", err)
	}
	if len(res.Created) != 2 {
		t.Fatalf("created = %+v, want sara+reza", res.Created)
	}
	for _, created := range res.Created {
		if created.SubID != created.Email {
			t.Fatalf("subId %q != email %q", created.SubID, created.Email)
		}
		if created.TotalGB != 30*gib || created.ExpiryTime == 0 {
			t.Fatalf("plan not stamped on %+v", created)
		}
	}
	reasons := map[string]string{}
	for _, skip := range res.Skipped {
		reasons[skip.Email] = skip.Reason
	}
	if reasons["sara"] == "" || reasons["taken"] == "" || reasons["bad name"] == "" {
		t.Fatalf("skip reasons incomplete: %+v", res.Skipped)
	}
	if rec := lookupClientRecord(t, "sara"); rec.Group != "paid" {
		t.Fatalf("group = %q, want paid", rec.Group)
	}
}

// Item 18: Persian customer message with Jalali expiry and support handling.
func TestCustomerMessage(t *testing.T) {
	setupBulkDB(t)
	svc := &ClientService{}
	inboundSvc := &InboundService{}
	ib := mkInbound(t, 24107, model.VLESS, `{"clients":[]}`)
	// 2024-01-01 local = 1402/10/11 Jalali (reference date of the converter).
	expiry := time.Date(2024, 1, 1, 23, 59, 0, 0, time.Local).UnixMilli()
	if _, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "msg", Enable: true, TotalGB: 50 * gib, ExpiryTime: expiry},
		InboundIds: []int{ib.Id},
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	msg, err := svc.BuildCustomerMessage(inboundSvc, "panel.example", "msg", "@mysupport")
	if err != nil {
		t.Fatalf("BuildCustomerMessage: %v", err)
	}
	if msg.ExpiryJalali != "1402/10/11" {
		t.Fatalf("jalali = %q, want 1402/10/11", msg.ExpiryJalali)
	}
	for _, want := range []string{"سلام msg", "50 گیگابایت", "1402/10/11", "@mysupport"} {
		if !strings.Contains(msg.Text, want) {
			t.Fatalf("message missing %q:\n%s", want, msg.Text)
		}
	}
	msg, err = svc.BuildCustomerMessage(inboundSvc, "panel.example", "msg", "")
	if err != nil {
		t.Fatalf("BuildCustomerMessage no support: %v", err)
	}
	if !strings.Contains(msg.Text, "{support}") {
		t.Fatalf("support placeholder missing:\n%s", msg.Text)
	}
	if got := jalaliDateLabel(0); got != "" {
		t.Fatalf("unlimited jalali = %q, want empty", got)
	}
}
