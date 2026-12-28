package service

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Routing presets (parham): one-click routing rule bundles merged into the
// xray template config without touching user rules. Preset rules carry a
// ruleTag of "parham-preset:<name>" (plus a suffix when a preset needs more
// than one rule), which is what makes apply idempotent and remove exact:
// both operations only ever add/drop rules with that tag.
//
// Note on adult-block: adult_site.go is a classifier for the visited-sites
// labels and the Telegram watcher — it has no routing/blocking mechanism to
// reuse, and its ~1.16M-domain list cannot be inlined into a routing rule.
// The preset therefore blocks geosite:category-porn from the panel's
// geosite.dat, the standard equivalent.

const routingPresetTagPrefix = "parham-preset:"

type routingPresetDef struct {
	Name        string
	Description string
	// rules are inserted in order, right after the api rule.
	rules []map[string]any
	// outbound ensured to exist (tag -> raw outbound) before rules point at it.
	outboundTag string
	outbound    map[string]any
}

var routingPresetDefs = []routingPresetDef{
	{
		Name:        "iran-direct",
		Description: "Iranian IPs and domains go direct (geoip:ir, geosite:category-ir)",
		rules: []map[string]any{
			{"type": "field", "ruleTag": routingPresetTagPrefix + "iran-direct:ip",
				"ip": []string{"geoip:ir"}, "outboundTag": "direct"},
			{"type": "field", "ruleTag": routingPresetTagPrefix + "iran-direct:domain",
				"domain": []string{"geosite:category-ir"}, "outboundTag": "direct"},
		},
		outboundTag: "direct",
		outbound:    map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{}},
	},
	{
		Name:        "ads-block",
		Description: "Block advertising domains (geosite:category-ads-all)",
		rules: []map[string]any{
			{"type": "field", "ruleTag": routingPresetTagPrefix + "ads-block",
				"domain": []string{"geosite:category-ads-all"}, "outboundTag": "blocked"},
		},
		outboundTag: "blocked",
		outbound:    map[string]any{"tag": "blocked", "protocol": "blackhole", "settings": map[string]any{}},
	},
	{
		Name:        "adult-block",
		Description: "Block adult domains (geosite:category-porn)",
		rules: []map[string]any{
			{"type": "field", "ruleTag": routingPresetTagPrefix + "adult-block",
				"domain": []string{"geosite:category-porn"}, "outboundTag": "blocked"},
		},
		outboundTag: "blocked",
		outbound:    map[string]any{"tag": "blocked", "protocol": "blackhole", "settings": map[string]any{}},
	},
}

// RoutingPresetState is one preset's presence in the current template.
type RoutingPresetState struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Applied     bool   `json:"applied"`
}

func routingPresetByName(name string) (*routingPresetDef, error) {
	for i := range routingPresetDefs {
		if routingPresetDefs[i].Name == name {
			return &routingPresetDefs[i], nil
		}
	}
	return nil, fmt.Errorf("unknown routing preset %q", name)
}

// ListRoutingPresets reports every preset and whether it is applied.
func (s *XraySettingService) ListRoutingPresets() ([]RoutingPresetState, error) {
	template, err := s.GetXrayConfigTemplate()
	if err != nil {
		return nil, err
	}
	applied, err := appliedRoutingPresets(template)
	if err != nil {
		return nil, err
	}
	out := make([]RoutingPresetState, 0, len(routingPresetDefs))
	for _, def := range routingPresetDefs {
		out = append(out, RoutingPresetState{Name: def.Name, Description: def.Description, Applied: applied[def.Name]})
	}
	return out, nil
}

// ApplyRoutingPreset merges a preset's rules into the template (idempotent)
// and reconciles the running core.
func (s *XraySettingService) ApplyRoutingPreset(name string) error {
	def, err := routingPresetByName(name)
	if err != nil {
		return err
	}
	template, err := s.GetXrayConfigTemplate()
	if err != nil {
		return err
	}
	updated, err := applyRoutingPreset(template, def)
	if err != nil {
		return err
	}
	return s.saveAndReconcile(updated)
}

// RemoveRoutingPreset drops a preset's rules from the template. The
// direct/blocked outbounds are left in place: user rules may point at them.
func (s *XraySettingService) RemoveRoutingPreset(name string) error {
	def, err := routingPresetByName(name)
	if err != nil {
		return err
	}
	template, err := s.GetXrayConfigTemplate()
	if err != nil {
		return err
	}
	updated, err := removeRoutingPreset(template, def.Name)
	if err != nil {
		return err
	}
	return s.saveAndReconcile(updated)
}

func (s *XraySettingService) saveAndReconcile(template string) error {
	if err := s.SaveXraySetting(template); err != nil {
		return err
	}
	xrayService := &XrayService{}
	if xrayService.IsXrayRunning() {
		return xrayService.RestartXray(false)
	}
	return nil
}

// --- pure template transforms (unit-tested) ---

type presetTemplate struct {
	cfg      map[string]json.RawMessage
	routing  map[string]json.RawMessage
	rules    []json.RawMessage
	outbound []json.RawMessage
}

func parsePresetTemplate(raw string) (*presetTemplate, error) {
	t := &presetTemplate{cfg: map[string]json.RawMessage{}, routing: map[string]json.RawMessage{}}
	if err := json.Unmarshal([]byte(raw), &t.cfg); err != nil {
		return nil, fmt.Errorf("xray template config invalid: %w", err)
	}
	if r, ok := t.cfg["routing"]; ok && len(r) > 0 {
		if err := json.Unmarshal(r, &t.routing); err != nil {
			return nil, fmt.Errorf("xray template routing invalid: %w", err)
		}
	}
	if r, ok := t.routing["rules"]; ok && len(r) > 0 {
		if err := json.Unmarshal(r, &t.rules); err != nil {
			return nil, fmt.Errorf("xray template routing rules invalid: %w", err)
		}
	}
	if o, ok := t.cfg["outbounds"]; ok && len(o) > 0 {
		if err := json.Unmarshal(o, &t.outbound); err != nil {
			return nil, fmt.Errorf("xray template outbounds invalid: %w", err)
		}
	}
	return t, nil
}

func (t *presetTemplate) render() (string, error) {
	rulesJSON, err := json.Marshal(t.rules)
	if err != nil {
		return "", err
	}
	t.routing["rules"] = rulesJSON
	routingJSON, err := json.Marshal(t.routing)
	if err != nil {
		return "", err
	}
	t.cfg["routing"] = routingJSON
	outboundJSON, err := json.Marshal(t.outbound)
	if err != nil {
		return "", err
	}
	t.cfg["outbounds"] = outboundJSON
	out, err := json.MarshalIndent(t.cfg, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func ruleTagOf(raw json.RawMessage) string {
	var probe struct {
		RuleTag string `json:"ruleTag"`
	}
	_ = json.Unmarshal(raw, &probe)
	return probe.RuleTag
}

func isPresetRule(raw json.RawMessage, preset string) bool {
	tag := ruleTagOf(raw)
	return tag == routingPresetTagPrefix+preset ||
		strings.HasPrefix(tag, routingPresetTagPrefix+preset+":")
}

func appliedRoutingPresets(raw string) (map[string]bool, error) {
	t, err := parsePresetTemplate(raw)
	if err != nil {
		return nil, err
	}
	applied := make(map[string]bool)
	for _, def := range routingPresetDefs {
		for _, rule := range t.rules {
			if isPresetRule(rule, def.Name) {
				applied[def.Name] = true
				break
			}
		}
	}
	return applied, nil
}

func applyRoutingPreset(raw string, def *routingPresetDef) (string, error) {
	t, err := parsePresetTemplate(raw)
	if err != nil {
		return "", err
	}
	// Ensure the target outbound exists; never rewrite an existing one.
	found := false
	for _, ob := range t.outbound {
		var probe struct {
			Tag string `json:"tag"`
		}
		_ = json.Unmarshal(ob, &probe)
		if probe.Tag == def.outboundTag {
			found = true
			break
		}
	}
	if !found {
		rawOb, err := json.Marshal(def.outbound)
		if err != nil {
			return "", err
		}
		t.outbound = append(t.outbound, rawOb)
	}
	// Drop any previous copy of this preset, keep every user rule as-is.
	kept := make([]json.RawMessage, 0, len(t.rules))
	for _, rule := range t.rules {
		if !isPresetRule(rule, def.Name) {
			kept = append(kept, rule)
		}
	}
	presetRules := make([]json.RawMessage, 0, len(def.rules))
	for _, r := range def.rules {
		rawRule, err := json.Marshal(r)
		if err != nil {
			return "", err
		}
		presetRules = append(presetRules, rawRule)
	}
	// Insert right after the api rule so preset rules win over user
	// catch-alls but never shadow the internal api routing.
	insertAt := 0
	for i, rule := range kept {
		var asMap map[string]any
		if json.Unmarshal(rule, &asMap) == nil && isApiRule(asMap) {
			insertAt = i + 1
			break
		}
	}
	t.rules = append(kept[:insertAt], append(presetRules, kept[insertAt:]...)...)
	return t.render()
}

func removeRoutingPreset(raw, preset string) (string, error) {
	t, err := parsePresetTemplate(raw)
	if err != nil {
		return "", err
	}
	kept := make([]json.RawMessage, 0, len(t.rules))
	for _, rule := range t.rules {
		if !isPresetRule(rule, preset) {
			kept = append(kept, rule)
		}
	}
	t.rules = kept
	return t.render()
}
