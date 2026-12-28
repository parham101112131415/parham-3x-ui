package service

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// stubImportRestart makes import/merge/bundle Xray restarts succeed (or fail
// the first failFirst times) without a real Xray binary.
func stubImportRestart(t *testing.T, failFirst int) {
	t.Helper()
	orig := importRestartXray
	calls := 0
	importRestartXray = func(s *ServerService) error {
		calls++
		if calls <= failFirst {
			return errors.New("stub xray start failure")
		}
		return nil
	}
	t.Cleanup(func() { importRestartXray = orig })
}

func setMarker(t *testing.T, value string) {
	t.Helper()
	db := database.GetDB()
	if err := db.Where("key = ?", "mergeTestMarker").Delete(&model.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Setting{Key: "mergeTestMarker", Value: value}).Error; err != nil {
		t.Fatal(err)
	}
}

func getMarker(t *testing.T) string {
	t.Helper()
	var st model.Setting
	if err := database.GetDB().Where("key = ?", "mergeTestMarker").First(&st).Error; err != nil {
		return ""
	}
	return st.Value
}

// buildForeignDB seeds a separate panel DB via seed, returns its file bytes,
// and reopens the current panel DB.
func buildForeignDB(t *testing.T, seed func(t *testing.T)) []byte {
	t.Helper()
	currentPath := config.GetDBPath()
	foreignPath := filepath.Join(t.TempDir(), "foreign.db")
	if err := database.InitDB(foreignPath); err != nil {
		t.Fatalf("InitDB(foreign): %v", err)
	}
	if _, _, err := database.EnsureFirstUser(); err != nil {
		t.Fatal(err)
	}
	seed(t)
	if err := database.CloseDB(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(foreignPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.InitDB(currentPath); err != nil {
		t.Fatalf("reopen current DB: %v", err)
	}
	return data
}

func TestEncryptedBackupRoundtripAndWrongPassword(t *testing.T) {
	setupConflictDB(t)
	svc := &ServerService{}
	enc, name, err := svc.GetEncryptedDb("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, ".enc") || !isEncryptedBackup(enc) {
		t.Fatalf("unexpected encrypted export name/format: %s", name)
	}
	plain, err := decryptBackup(enc, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if sniffImportKind(plain) != importKindSQLiteDB {
		t.Fatal("decrypted backup is not a SQLite database")
	}
	if _, err := decryptBackup(enc, "wrong"); err == nil ||
		!strings.Contains(err.Error(), "wrong password") {
		t.Fatalf("wrong password error = %v", err)
	}
	if _, err := decryptBackup(enc, ""); err == nil ||
		!strings.Contains(err.Error(), "password-encrypted") {
		t.Fatalf("missing password error = %v", err)
	}
	if _, _, err := svc.GetEncryptedDb(""); err == nil {
		t.Fatal("empty password export must fail")
	}
}

func TestRestorePointsCapListDelete(t *testing.T) {
	setupConflictDB(t)
	svc := &ServerService{}
	var first *RestorePoint
	for i := 0; i < maxRestorePoints+2; i++ {
		rp, err := svc.CreateRestorePoint("manual test")
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = rp
		}
		if rp.Size == 0 || rp.Reason != "manual test" || rp.Kind != "sqlite" {
			t.Fatalf("bad restore point: %+v", rp)
		}
	}
	points, err := svc.ListRestorePoints()
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != maxRestorePoints {
		t.Fatalf("cap: got %d points, want %d", len(points), maxRestorePoints)
	}
	if points[0].CreatedAt < points[len(points)-1].CreatedAt {
		t.Fatal("points not newest-first")
	}
	if err := svc.DeleteRestorePoint(points[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteRestorePoint("../../etc/passwd"); err == nil {
		t.Fatal("path traversal id must be rejected")
	}
	if err := svc.RollbackRestorePoint(first.ID); err == nil {
		t.Fatal("pruned restore point must not roll back")
	}
}

func TestSafeImportSnapshotsAndRollback(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 0)
	setMarker(t, "original")
	foreign := buildForeignDB(t, func(t *testing.T) { setMarker(t, "imported") })
	if getMarker(t) != "original" {
		t.Fatalf("marker after foreign build = %q", getMarker(t))
	}

	svc := &ServerService{}
	if err := svc.ImportDB(bytesFile{bytes.NewReader(foreign)}, true); err != nil {
		t.Fatal(err)
	}
	if getMarker(t) != "imported" {
		t.Fatalf("marker after import = %q", getMarker(t))
	}
	points, err := svc.ListRestorePoints()
	if err != nil || len(points) != 1 || points[0].Reason != "pre-import" {
		t.Fatalf("restore points after import: %+v err=%v", points, err)
	}

	if err := svc.RollbackRestorePoint(points[0].ID); err != nil {
		t.Fatal(err)
	}
	if getMarker(t) != "original" {
		t.Fatalf("marker after rollback = %q", getMarker(t))
	}
	points, _ = svc.ListRestorePoints()
	foundPreRollback := false
	for _, p := range points {
		if p.Reason == "pre-rollback" {
			foundPreRollback = true
		}
	}
	if !foundPreRollback {
		t.Fatal("rollback did not snapshot the pre-rollback state")
	}
}

func TestImportRollsBackWhenXrayFails(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 1) // first restart (on imported DB) fails
	setMarker(t, "original")
	foreign := buildForeignDB(t, func(t *testing.T) { setMarker(t, "imported") })

	svc := &ServerService{}
	err := svc.ImportDB(bytesFile{bytes.NewReader(foreign)}, true)
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("import error = %v, want rollback report", err)
	}
	if getMarker(t) != "original" {
		t.Fatalf("marker after failed import = %q, want original", getMarker(t))
	}
}

func TestImportInvalidFileLeavesDBUntouched(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 0)
	setMarker(t, "original")
	svc := &ServerService{}
	err := svc.ImportDB(bytesFile{bytes.NewReader([]byte("not a database at all"))}, true)
	if err == nil {
		t.Fatal("garbage import must fail")
	}
	// Corrupt SQLite header passes sniffing but must fail integrity_check.
	corrupt := append([]byte("SQLite format 3\x00"), make([]byte, 4096)...)
	if err := svc.ImportDB(bytesFile{bytes.NewReader(corrupt)}, true); err == nil {
		t.Fatal("corrupt sqlite import must fail")
	}
	if getMarker(t) != "original" {
		t.Fatalf("marker = %q, want original", getMarker(t))
	}
	if points, _ := svc.ListRestorePoints(); len(points) != 0 {
		t.Fatalf("invalid imports created %d restore points", len(points))
	}
}

func TestEncryptedImportWrongThenRightPassword(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 0)
	setMarker(t, "original")
	foreign := buildForeignDB(t, func(t *testing.T) { setMarker(t, "imported") })
	enc, err := encryptBackup(foreign, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	svc := &ServerService{}
	err = svc.ImportDBWithPassword(bytesFile{bytes.NewReader(enc)}, true, "nope")
	if err == nil || !strings.Contains(err.Error(), "wrong password") {
		t.Fatalf("wrong password import error = %v", err)
	}
	if getMarker(t) != "original" {
		t.Fatalf("marker after wrong password = %q", getMarker(t))
	}
	if err := svc.ImportDBWithPassword(bytesFile{bytes.NewReader(enc)}, true, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if getMarker(t) != "imported" {
		t.Fatalf("marker after encrypted import = %q", getMarker(t))
	}
}

func seedInboundClient(t *testing.T, remark, tag string, port int, email, uuid, subId string) (*model.Inbound, *model.ClientRecord) {
	t.Helper()
	db := database.GetDB()
	settings, _ := json.Marshal(map[string]any{"clients": []map[string]any{
		{"email": email, "id": uuid, "subId": subId, "enable": true},
	}})
	ib := &model.Inbound{Remark: remark, Tag: tag, Port: port, Protocol: model.VLESS,
		Enable: true, Settings: string(settings), StreamSettings: `{"network":"tcp"}`}
	if err := db.Create(ib).Error; err != nil {
		t.Fatal(err)
	}
	rec := &model.ClientRecord{Email: email, UUID: uuid, SubID: subId, Enable: true}
	if err := db.Create(rec).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ClientInbound{ClientId: rec.Id, InboundId: ib.Id}).Error; err != nil {
		t.Fatal(err)
	}
	return ib, rec
}

func TestMergeImport(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 0)
	// Current panel: inbound A + existing client.
	seedInboundClient(t, "A", "in-a", 443, "existing@x", "uuid-existing", "sub-existing")

	foreign := buildForeignDB(t, func(t *testing.T) {
		// Source: same inbound A (match), new inbound B, existing client
		// (skip, different UUID), new client on both inbounds, host on B.
		ibA, _ := seedInboundClient(t, "A", "in-a", 443, "existing@x", "uuid-other", "sub-other")
		ibB, newRec := seedInboundClient(t, "B", "in-b", 8443, "new@x", "uuid-new", "sub-new")
		db := database.GetDB()
		// new client also on A; existing client also on B.
		var existing model.ClientRecord
		if err := db.Where("email = ?", "existing@x").First(&existing).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.ClientInbound{ClientId: newRec.Id, InboundId: ibA.Id}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.ClientInbound{ClientId: existing.Id, InboundId: ibB.Id}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.Host{GroupId: "g1", InboundId: ibB.Id, Remark: "cdn",
			Address: "old.example.com", Port: 8443, Security: "same"}).Error; err != nil {
			t.Fatal(err)
		}
	})

	svc := &ServerService{}
	report, err := svc.MergeImportDB(bytesFile{bytes.NewReader(foreign)}, "")
	if err != nil {
		t.Fatal(err)
	}
	if report.InboundsCreated != 1 || report.InboundsMatched != 1 ||
		report.ClientsCreated != 1 || report.ClientsSkipped != 1 ||
		report.HostsCreated != 1 || report.HostsSkipped != 0 || report.RolledBack {
		t.Fatalf("unexpected merge report: %+v", report)
	}
	if report.RestorePointID == "" {
		t.Fatal("merge took no restore point")
	}

	db := database.GetDB()
	var newClient, existingClient model.ClientRecord
	if err := db.Where("email = ?", "new@x").First(&newClient).Error; err != nil {
		t.Fatal(err)
	}
	if newClient.UUID != "uuid-new" || newClient.SubID != "sub-new" {
		t.Fatalf("new client identity not preserved: %+v", newClient)
	}
	if err := db.Where("email = ?", "existing@x").First(&existingClient).Error; err != nil {
		t.Fatal(err)
	}
	if existingClient.UUID != "uuid-existing" {
		t.Fatalf("existing client UUID overwritten: %q", existingClient.UUID)
	}
	var ibB model.Inbound
	if err := db.Where("remark = ?", "B").First(&ibB).Error; err != nil {
		t.Fatal(err)
	}
	entries := parseSettingsClients(ibB.Settings)
	byEmail := map[string]map[string]any{}
	for _, e := range entries {
		byEmail[e["email"].(string)] = e
	}
	if byEmail["new@x"]["id"] != "uuid-new" {
		t.Fatalf("B settings missing new client: %v", entries)
	}
	if byEmail["existing@x"]["id"] != "uuid-existing" {
		t.Fatalf("B settings existing client must keep local UUID: %v", entries)
	}
	var links int64
	db.Model(&model.ClientInbound{}).Where("inbound_id = ?", ibB.Id).Count(&links)
	if links != 2 {
		t.Fatalf("B client_inbounds = %d, want 2", links)
	}
	var host model.Host
	if err := db.Where("remark = ?", "cdn").First(&host).Error; err != nil {
		t.Fatal(err)
	}
	if host.InboundId != ibB.Id {
		t.Fatalf("host inbound not remapped: %d != %d", host.InboundId, ibB.Id)
	}
	// Merging again is a no-op (everything matches/skips).
	report2, err := svc.MergeImportDB(bytesFile{bytes.NewReader(foreign)}, "")
	if err != nil {
		t.Fatal(err)
	}
	if report2.InboundsCreated != 0 || report2.ClientsCreated != 0 || report2.HostsCreated != 0 {
		t.Fatalf("second merge not idempotent: %+v", report2)
	}
}

func TestBundleExportImportWithAddressRewrite(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 0)
	setMarker(t, "bundled")

	certPath := filepath.Join(t.TempDir(), "web.pem")
	if err := os.WriteFile(certPath, []byte("CERTDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	if err := db.Create(&model.Setting{Key: "webCertFile", Value: certPath}).Error; err != nil {
		t.Fatal(err)
	}
	ib, _ := seedInboundClient(t, "A", "in-a", 443, "c@x", "uuid-c", "sub-c")
	if err := db.Create(&model.Host{GroupId: "g1", InboundId: ib.Id, Remark: "h",
		Address: "old.example.com", Port: 443, Security: "same"}).Error; err != nil {
		t.Fatal(err)
	}

	svc := &ServerService{}
	bundle, name, err := svc.ExportBundle()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, "-bundle.zip") {
		t.Fatalf("bundle name = %s", name)
	}
	zr, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["manifest.json"] || !names["x-ui.db"] || !names["certs/00-web.pem"] {
		t.Fatalf("bundle entries = %v", names)
	}

	// Diverge locally, then import the bundle onto "the new server".
	setMarker(t, "diverged")
	if err := os.Remove(certPath); err != nil {
		t.Fatal(err)
	}
	result, err := svc.ImportBundle(bytesFile{bytes.NewReader(bundle)}, BundleImportOptions{
		KeepHostSettings: true,
		RewriteAddress:   "203.0.113.7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if getMarker(t) != "bundled" {
		t.Fatalf("marker after bundle import = %q", getMarker(t))
	}
	if data, err := os.ReadFile(certPath); err != nil || string(data) != "CERTDATA" {
		t.Fatalf("cert not restored: %q err=%v", data, err)
	}
	if result.AddressRewrite == nil || result.AddressRewrite.Hosts != 1 ||
		result.AddressRewrite.Address != "203.0.113.7" {
		t.Fatalf("address rewrite result: %+v", result.AddressRewrite)
	}
	var host model.Host
	if err := database.GetDB().Where("remark = ?", "h").First(&host).Error; err != nil {
		t.Fatal(err)
	}
	if host.Address != "203.0.113.7" {
		t.Fatalf("host address = %q, want rewritten", host.Address)
	}
	if result.RestorePointID == "" {
		t.Fatal("bundle import took no restore point")
	}
}

func TestBundleImportRejectsGarbage(t *testing.T) {
	setupConflictDB(t)
	stubImportRestart(t, 0)
	setMarker(t, "original")
	svc := &ServerService{}
	if _, err := svc.ImportBundle(bytesFile{bytes.NewReader([]byte("nope"))},
		BundleImportOptions{KeepHostSettings: true}); err == nil {
		t.Fatal("garbage bundle must fail")
	}
	if getMarker(t) != "original" {
		t.Fatalf("marker = %q", getMarker(t))
	}
}
