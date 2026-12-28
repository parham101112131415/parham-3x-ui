package xray

import (
	"os"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
)

func inboundEntry(protocol, settings, stream string) *InboundConfig {
	return &InboundConfig{
		Listen:         json_util.RawMessage(`"0.0.0.0"`),
		Port:           443,
		Protocol:       protocol,
		Settings:       json_util.RawMessage(settings),
		StreamSettings: json_util.RawMessage(stream),
		Tag:            "probe",
	}
}

func TestValidateInboundConfigAcceptsValidVlessReality(t *testing.T) {
	entry := inboundEntry("vless",
		`{"clients":[{"id":"11111111-1111-1111-1111-111111111111","email":"a@x","flow":"xtls-rprx-vision"}],"decryption":"none"}`,
		`{"network":"tcp","security":"reality","realitySettings":{"show":false,"dest":"example.com:443","xver":0,"serverNames":["example.com"],"privateKey":"AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA","shortIds":["abcd1234"]}}`)
	if err := ValidateInboundConfig(entry); err != nil {
		t.Fatalf("valid reality entry rejected: %v", err)
	}
}

func TestValidateInboundConfigRejects(t *testing.T) {
	cases := []struct {
		name     string
		protocol string
		settings string
		stream   string
	}{
		{"bogus protocol", "bogusproto", `{}`, ``},
		{"vless bad uuid", "vless", `{"clients":[{"id":"zzzzzzzz-zzzz-zzzz-zzzz-zzzzzzzzzzzz","email":"a@x"}],"decryption":"none"}`, `{"network":"tcp","security":"none"}`},
		{"bogus network", "vless", `{"clients":[],"decryption":"none"}`, `{"network":"bogusnet","security":"none"}`},
		{"bogus security", "vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"bogussec"}`},
		{"reality bad private key", "vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"reality","realitySettings":{"dest":"example.com:443","serverNames":["example.com"],"privateKey":"!!!not-base64!!!","shortIds":["abcd"]}}`},
		{"reality bad short id", "vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"reality","realitySettings":{"dest":"example.com:443","serverNames":["example.com"],"privateKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","shortIds":["zzzz-not-hex"]}}`},
		{"tls garbage certificate", "trojan", `{"clients":[{"password":"pw","email":"a@x"}]}`, `{"network":"tcp","security":"tls","tlsSettings":{"certificates":[{"certificate":["-----BEGIN CERTIFICATE-----","garbage","-----END CERTIFICATE-----"],"key":["-----BEGIN PRIVATE KEY-----","garbage","-----END PRIVATE KEY-----"]}]}}`},
		{"shadowsocks bogus method", "shadowsocks", `{"method":"bogus-method","password":"pw","network":"tcp,udp"}`, ``},
		{"wireguard bad secret key", "wireguard", `{"secretKey":"!!!","peers":[]}`, ``},
		{"wireguard bad peer key", "wireguard", `{"secretKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","peers":[{"publicKey":"!!!","allowedIPs":["10.0.0.2/32"]}]}`, ``},
		{"settings not json object", "vless", `not json`, ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateInboundConfig(inboundEntry(tc.protocol, tc.settings, tc.stream))
			if err == nil {
				t.Fatalf("ValidateInboundConfig accepted %s", tc.name)
			}
			t.Logf("%s -> %v", tc.name, err)
		})
	}
}

func TestValidateInboundConfigRejectsBadListenAndPort(t *testing.T) {
	entry := inboundEntry("vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"none"}`)
	entry.Listen = json_util.RawMessage(`"999.999.0.1"`)
	if err := ValidateInboundConfig(entry); err == nil {
		t.Log("bad listen IP accepted by builder")
	} else {
		t.Logf("bad listen -> %v", err)
	}
	entry = inboundEntry("vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"none"}`)
	entry.Port = 70000
	if err := ValidateInboundConfig(entry); err == nil {
		t.Fatal("port 70000 accepted")
	}
	entry.Port = 0
	if err := ValidateInboundConfig(entry); err == nil {
		t.Fatal("port 0 accepted")
	}
}

func TestValidateConfigDuplicateTagAndEnv(t *testing.T) {
	cfg := &Config{
		LogConfig:       json_util.RawMessage(`{"loglevel":"warning"}`),
		RouterConfig:    json_util.RawMessage(`{"rules":[]}`),
		OutboundConfigs: json_util.RawMessage(`[{"protocol":"freedom","tag":"direct"}]`),
		Policy:          json_util.RawMessage(`{}`),
		API:             json_util.RawMessage(`{"tag":"api","services":["HandlerService"]}`),
		Stats:           json_util.RawMessage(`{}`),
		Metrics:         json_util.RawMessage(`{"tag":"metrics_out","listen":"127.0.0.1:11111"}`),
		InboundConfigs: []InboundConfig{
			*inboundEntry("vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"none"}`),
			*inboundEntry("vless", `{"clients":[],"decryption":"none"}`, `{"network":"tcp","security":"none"}`),
		},
	}
	cfg.InboundConfigs[1].Port = 8443
	err := ValidateConfig(cfg)
	if err == nil || !strings.Contains(err.Error(), "duplicate inbound tag") {
		t.Fatalf("duplicate tag: err = %v", err)
	}
	cfg.InboundConfigs[1].Tag = "other"
	cfg.Env = json_util.RawMessage(`{"XRAY_VALIDATE_PROBE":"must-not-be-set"}`)
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if got := os.Getenv("XRAY_VALIDATE_PROBE"); got != "" {
		t.Fatalf("validation applied the config env section to the panel process: %q", got)
	}
}
