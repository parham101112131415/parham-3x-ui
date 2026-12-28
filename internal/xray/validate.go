package xray

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xtls/xray-core/common/uuid"
	"github.com/xtls/xray-core/infra/conf"

	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// ValidateConfig builds a complete generated config through xray-core's own
// config loader (infra/conf), in-process. It is the parse/build half of
// `xray run -test`: every section — log, routing, dns, policy, api, metrics,
// inbounds, outbounds, stream settings, finalmask — goes through the exact
// builders the core runs on the config file at startup, so a config that
// passes here cannot die at startup on a config-shape error.
//
// It deliberately stops at Build and never constructs a core instance
// (core.New): instance construction registers a process-global log handler,
// opens the config's log files, and builds proxy servers (a WireGuard
// inbound creates its TUN stack there) — side effects that are fine in the
// throwaway `xray -test` process and unacceptable inside the panel. Errors
// only a proxy/app constructor raises, and anything that needs a bind, are
// therefore not covered; the panel's port-conflict and bind-conflict guards
// cover the bind side separately.
//
// A panic inside a core builder is recovered and returned as an error: the
// same input would panic the core at startup, and validation must never take
// the panel down with it.
func ValidateConfig(cfg *Config) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = common.NewErrorf("xray config builder panicked: %v", r)
		}
	}()
	if cfg == nil {
		return common.NewError("xray config is nil")
	}
	// The core's proxyman refuses a second handler under an existing tag at
	// instance construction, which Build alone does not check.
	seen := make(map[string]struct{}, len(cfg.InboundConfigs))
	for i := range cfg.InboundConfigs {
		tag := cfg.InboundConfigs[i].Tag
		if _, dup := seen[tag]; dup {
			return common.NewErrorf("duplicate inbound tag %q in xray config", tag)
		}
		seen[tag] = struct{}{}
	}
	ensureXrayAssetLocation()
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	parsed := new(conf.Config)
	if err := json.Unmarshal(raw, parsed); err != nil {
		return err
	}
	// conf.Config.Build applies the env section with os.Setenv. That is the
	// core process's business; validation must not mutate the panel's
	// environment, and env values cannot make an otherwise invalid config
	// valid, so drop the section before building.
	parsed.Env = nil
	for i := range parsed.InboundConfigs {
		localizeNoiseScripts(parsed.InboundConfigs[i].StreamSetting)
	}
	for i := range parsed.OutboundConfigs {
		localizeNoiseScripts(parsed.OutboundConfigs[i].StreamSetting)
	}
	if _, err := parsed.Build(); err != nil {
		return err
	}
	return nil
}

// ValidateInboundConfig builds one generated inbound entry through
// xray-core's inbound detour loader, the same builder the live AddInbound
// gRPC path uses. It attributes a failure to this inbound alone, independent
// of whatever else the full config carries.
func ValidateInboundConfig(inbound *InboundConfig) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = common.NewErrorf("xray inbound builder panicked: %v", r)
		}
	}()
	if inbound == nil {
		return common.NewError("xray inbound config is nil")
	}
	if err := checkInboundConstructorInputs(inbound); err != nil {
		return err
	}
	ensureXrayAssetLocation()
	raw, err := json.Marshal(inbound)
	if err != nil {
		return err
	}
	detour := new(conf.InboundDetourConfig)
	if err := json.Unmarshal(raw, detour); err != nil {
		return fmt.Errorf("inbound %q: %w", inbound.Tag, err)
	}
	localizeNoiseScripts(detour.StreamSetting)
	if _, err := detour.Build(); err != nil {
		return err
	}
	return nil
}

// checkInboundConstructorInputs covers the inbound inputs the core only
// rejects while constructing the instance or its listeners — after
// conf.Build has already succeeded — but that are cheap and side-effect-free
// to judge here, mirroring the core's own parsers so nothing the core accepts
// is refused:
//
//   - a port outside 1-65535 (the listener bind would fail at startup);
//   - a vless/vmess client id the core's uuid parser rejects (it hashes
//     short strings into a v5 UUID, so only malformed 31-36 character or
//     over-long ids fail — exactly ParseString's rule);
//   - an inline TLS certificate/key pair that does not parse as a matching
//     X509 key pair. File-based certificates are not read: the file may
//     legitimately be provisioned after the save, and presence is already
//     checked panel-side.
func checkInboundConstructorInputs(inbound *InboundConfig) error {
	if inbound.Port < 1 || inbound.Port > 65535 {
		return common.NewErrorf("inbound %q: port %d is outside 1-65535", inbound.Tag, inbound.Port)
	}
	if inbound.Protocol == "vless" || inbound.Protocol == "vmess" {
		var settings struct {
			Clients []struct {
				ID    string `json:"id"`
				Email string `json:"email"`
			} `json:"clients"`
		}
		if len(inbound.Settings) > 0 && json.Unmarshal(inbound.Settings, &settings) == nil {
			for _, client := range settings.Clients {
				if _, err := uuid.ParseString(client.ID); err != nil {
					return common.NewErrorf("inbound %q: client %q has an id xray refuses: %v", inbound.Tag, client.Email, err)
				}
			}
		}
	}
	if len(inbound.StreamSettings) > 0 {
		var stream struct {
			Security    string `json:"security"`
			TLSSettings struct {
				Certificates []struct {
					CertificateFile string   `json:"certificateFile"`
					KeyFile         string   `json:"keyFile"`
					Certificate     []string `json:"certificate"`
					Key             []string `json:"key"`
					Usage           string   `json:"usage"`
				} `json:"certificates"`
			} `json:"tlsSettings"`
		}
		if json.Unmarshal(inbound.StreamSettings, &stream) == nil &&
			strings.EqualFold(stream.Security, "tls") {
			for i, cert := range stream.TLSSettings.Certificates {
				if cert.CertificateFile != "" || cert.KeyFile != "" ||
					strings.EqualFold(cert.Usage, "verify") {
					continue
				}
				certPEM := strings.Join(cert.Certificate, "\n")
				keyPEM := strings.Join(cert.Key, "\n")
				if strings.TrimSpace(certPEM) == "" || strings.TrimSpace(keyPEM) == "" {
					continue
				}
				if _, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM)); err != nil {
					return common.NewErrorf("inbound %q: TLS certificate %d does not parse as a matching certificate/key pair: %v", inbound.Tag, i+1, err)
				}
			}
		}
	}
	return nil
}
