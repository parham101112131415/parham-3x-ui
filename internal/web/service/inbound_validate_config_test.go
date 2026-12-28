package service

import (
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// minimalXrayTemplate has no geoip/geosite references, so a full-config build
// in a test environment without the dat files is decided by the config
// itself, not by missing assets.
const minimalXrayTemplate = `{
  "log": {"loglevel": "warning"},
  "api": {"tag": "api", "services": ["HandlerService", "LoggerService", "StatsService", "RoutingService"]},
  "inbounds": [{"listen": "127.0.0.1", "port": 62789, "protocol": "tunnel",
                "settings": {"rewriteAddress": "127.0.0.1"}, "tag": "api"}],
  "outbounds": [{"protocol": "freedom", "tag": "direct"},
                {"protocol": "blackhole", "settings": {}, "tag": "blocked"}],
  "routing": {"rules": [{"type": "field", "inboundTag": ["api"], "outboundTag": "api"}]},
  "policy": {}, "stats": {},
  "metrics": {"tag": "metrics_out", "listen": "127.0.0.1:11111"}
}`

const (
	validRealityStream = `{"network":"tcp","security":"reality","realitySettings":{"show":false,"dest":"example.com:443","xver":0,"serverNames":["example.com"],"privateKey":"AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA","shortIds":["abcd1234"]}}`
	badRealityStream   = `{"network":"tcp","security":"reality","realitySettings":{"show":false,"dest":"example.com:443","xver":0,"serverNames":["example.com"],"privateKey":"!!!not-a-key!!!","shortIds":["abcd1234"]}}`
	vlessSettings      = `{"clients":[{"id":"11111111-1111-1111-1111-111111111111","email":"a@x","enable":true,"flow":"xtls-rprx-vision"}],"decryption":"none"}`
)

func setupValidateDB(t *testing.T) {
	t.Helper()
	setupConflictDB(t)
	if err := (&SettingService{}).saveSetting("xrayTemplateConfig", minimalXrayTemplate); err != nil {
		t.Fatalf("save template: %v", err)
	}
}

func realityInbound(tag string, port int, stream string) *model.Inbound {
	return &model.Inbound{
		Tag: tag, Remark: tag, Enable: true, Listen: "", Port: port,
		Protocol: model.VLESS, Settings: vlessSettings, StreamSettings: stream,
		Sniffing: `{"enabled":true,"destOverride":["http","tls"]}`,
	}
}

func inboundRowCount(t *testing.T) int64 {
	t.Helper()
	var count int64
	if err := database.GetDB().Model(&model.Inbound{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAddInboundValidRealitySaves(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	if _, _, err := svc.AddInbound(realityInbound("good-reality", 26101, validRealityStream)); err != nil {
		t.Fatalf("valid inbound rejected: %v", err)
	}
	if got := inboundRowCount(t); got != 1 {
		t.Fatalf("rows = %d, want 1", got)
	}
}

func TestAddInboundBadRealityRejectedBeforeSave(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	_, _, err := svc.AddInbound(realityInbound("bad-reality", 26102, badRealityStream))
	if err == nil {
		t.Fatal("inbound with an invalid REALITY private key was saved")
	}
	if !strings.Contains(err.Error(), "not saved") {
		t.Fatalf("error does not say the inbound was not saved: %v", err)
	}
	if got := inboundRowCount(t); got != 0 {
		t.Fatalf("rows = %d, want 0 (DB must be unchanged)", got)
	}
}

// A disabled inbound is judged as the config it would produce once enabled:
// saving a broken one disabled only moves the core failure to the enable.
func TestAddInboundDisabledBadRejected(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	inbound := realityInbound("disabled-bad", 26103, badRealityStream)
	inbound.Enable = false
	if _, _, err := svc.AddInbound(inbound); err == nil {
		t.Fatal("disabled inbound with an invalid REALITY private key was saved")
	}
	if got := inboundRowCount(t); got != 0 {
		t.Fatalf("rows = %d, want 0", got)
	}
}

func TestUpdateInboundToBadConfigRejectedRowUnchanged(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	inbound := realityInbound("edit-me", 26104, validRealityStream)
	if _, _, err := svc.AddInbound(inbound); err != nil {
		t.Fatalf("seed: %v", err)
	}
	edit := *inbound
	edit.StreamSettings = badRealityStream
	if _, _, err := svc.UpdateInbound(&edit); err == nil {
		t.Fatal("update to an invalid REALITY private key was saved")
	}
	stored, err := svc.GetInbound(inbound.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.StreamSettings != validRealityStream {
		t.Fatalf("stored stream settings changed despite rejection:\n%s", stored.StreamSettings)
	}
}

// A row that was already broken before this gate existed stays editable, and
// fixing it saves; only breaking a previously valid entry is refused.
func TestUpdateInboundGrandfatheredBrokenRowStaysEditable(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	legacy := realityInbound("legacy-broken", 26105, badRealityStream)
	if err := database.GetDB().Create(legacy).Error; err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	edit := *legacy
	edit.Remark = "renamed"
	if _, _, err := svc.UpdateInbound(&edit); err != nil {
		t.Fatalf("remark edit on a grandfathered broken row rejected: %v", err)
	}
	fix := *legacy
	fix.StreamSettings = validRealityStream
	if _, _, err := svc.UpdateInbound(&fix); err != nil {
		t.Fatalf("fixing a grandfathered broken row rejected: %v", err)
	}
}

// When the template itself is what the core refuses, a valid inbound still
// saves (the failure predates it) but an invalid one does not.
func TestAddInboundWithBrokenTemplate(t *testing.T) {
	setupValidateDB(t)
	broken := strings.Replace(minimalXrayTemplate,
		`"protocol": "freedom"`, `"protocol": "bogus-outbound"`, 1)
	if err := (&SettingService{}).saveSetting("xrayTemplateConfig", broken); err != nil {
		t.Fatal(err)
	}
	svc := &InboundService{}
	if _, _, err := svc.AddInbound(realityInbound("good-under-broken-template", 26106, validRealityStream)); err != nil {
		t.Fatalf("valid inbound rejected because of a pre-broken template: %v", err)
	}
	if _, _, err := svc.AddInbound(realityInbound("bad-under-broken-template", 26107, badRealityStream)); err == nil {
		t.Fatal("invalid inbound saved under a broken template")
	}
	if got := inboundRowCount(t); got != 1 {
		t.Fatalf("rows = %d, want 1", got)
	}
}

// Sidecar protocols have no xray inbound entry; their creation must not be
// broken by the gate, routed or not.
func TestAddInboundMtprotoStillSaves(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	inbound := &model.Inbound{
		Tag: "mtproto-one", Remark: "mtproto-one", Enable: true, Port: 26108,
		Protocol: model.MTProto,
		Settings: `{"clients":[],"routeThroughXray":true}`,
	}
	if _, _, err := svc.AddInbound(inbound); err != nil {
		t.Fatalf("routed mtproto inbound rejected: %v", err)
	}
	if got := inboundRowCount(t); got != 1 {
		t.Fatalf("rows = %d, want 1", got)
	}
}

// A node inbound is judged on its own entry only, with the same
// grandfathering as a local update.
func TestValidateCandidateNodeInbound(t *testing.T) {
	setupValidateDB(t)
	nodeID := 7
	candidate := realityInbound("node-bad", 26109, badRealityStream)
	candidate.NodeID = &nodeID
	xs := &XrayService{}
	if err := xs.validateCandidateInbound(candidate, nil); err == nil {
		t.Fatal("bad node inbound accepted")
	}
	previous := realityInbound("node-bad", 26109, badRealityStream)
	previous.NodeID = &nodeID
	if err := xs.validateCandidateInbound(candidate, previous); err != nil {
		t.Fatalf("grandfathered node inbound edit rejected: %v", err)
	}
	good := realityInbound("node-good", 26110, validRealityStream)
	good.NodeID = &nodeID
	if err := xs.validateCandidateInbound(good, nil); err != nil {
		t.Fatalf("valid node inbound rejected: %v", err)
	}
}

// VLESS settings without "decryption" are API/import shorthand for "none";
// the core refuses the absent key, so generation heals it instead of the
// gate rejecting a save the frontend would have written in full.
func TestAddInboundVlessDecryptionShorthandHealed(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{}
	inbound := &model.Inbound{
		Tag: "shorthand", Remark: "shorthand", Enable: true, Port: 26112,
		Protocol:       model.VLESS,
		Settings:       `{"clients":[]}`,
		StreamSettings: `{"network":"tcp","security":"none"}`,
	}
	if _, _, err := svc.AddInbound(inbound); err != nil {
		t.Fatalf("shorthand vless inbound rejected: %v", err)
	}
	cfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	for i := range cfg.InboundConfigs {
		if cfg.InboundConfigs[i].Tag == "shorthand" &&
			!strings.Contains(string(cfg.InboundConfigs[i].Settings), `"decryption": "none"`) {
			t.Fatalf("generated settings lack healed decryption: %s", cfg.InboundConfigs[i].Settings)
		}
	}
}

// A master push is not re-judged on the node: it was validated where the
// operator acted, and refusing it would only desync the node.
func TestAddInboundFromNodeSyncSkipsGate(t *testing.T) {
	setupValidateDB(t)
	svc := &InboundService{FromNodeSync: true}
	if _, _, err := svc.AddInbound(realityInbound("pushed-bad", 26111, badRealityStream)); err != nil {
		t.Fatalf("node-sync push rejected by the gate: %v", err)
	}
	if got := inboundRowCount(t); got != 1 {
		t.Fatalf("rows = %d, want 1", got)
	}
}
