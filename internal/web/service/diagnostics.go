package service

// Diagnostics backend (items 2, 5, 9, 12, 14, 24): health check, per-inbound
// speed/latency ranking, DNS-vs-public-IP check, public IP detection and an
// honest best-effort external port check.
//
// Everything user-facing is returned as stable machine codes + params so the
// frontend owns fa/en translation; no English sentences are baked into the
// payload except the documented `method`/`note` fields that describe how a
// measurement was taken (those are also mirrored as codes).

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// ---------- shared seams (overridable in tests) ----------

type diagResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

type DiagnosticsService struct {
	inboundService InboundService
	hostService    HostService
	settingService SettingService
	xrayService    XrayService

	// seams; nil → production defaults
	dialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	listenPacket   func(network, addr string) (net.PacketConn, error)
	resolver       diagResolver
	httpClient     *http.Client
	publicIPEndpts []string
	speedBaseURL   string
	now            func() time.Time
	xrayRunning    func() bool
	// data seams so health/speed logic is testable without a DB
	loadInbounds func() ([]*model.Inbound, error)
	loadHosts    func() ([]*model.Host, error)
	// loadSub returns (enabled, port, listen, path, uriBase)
	loadSub func(requestHost string) (bool, int, string, string, string)
}

const (
	diagDialTimeout  = 1200 * time.Millisecond
	diagProbeTimeout = 3 * time.Second
	diagPublicIPTTL  = 5 * time.Minute
	diagSpeedDownCap = 10 << 20 // 10 MiB
	diagSpeedUpCap   = 5 << 20  // 5 MiB
	diagSpeedTimeout = 25 * time.Second
	defaultSpeedBase = "https://speed.cloudflare.com"
	diagUserAgent    = "parham-3x-ui-diagnostics"
)

var defaultPublicIPEndpoints = []string{
	"https://api.ipify.org",
	"https://ifconfig.me/ip",
	"https://icanhazip.com",
}

func (s *DiagnosticsService) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if s.dialContext != nil {
		return s.dialContext(ctx, network, addr)
	}
	d := net.Dialer{Timeout: diagDialTimeout}
	return d.DialContext(ctx, network, addr)
}

func (s *DiagnosticsService) packetListen(network, addr string) (net.PacketConn, error) {
	if s.listenPacket != nil {
		return s.listenPacket(network, addr)
	}
	return net.ListenPacket(network, addr)
}

func (s *DiagnosticsService) lookup() diagResolver {
	if s.resolver != nil {
		return s.resolver
	}
	return net.DefaultResolver
}

func (s *DiagnosticsService) client() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: diagSpeedTimeout}
}

func (s *DiagnosticsService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *DiagnosticsService) inbounds() ([]*model.Inbound, error) {
	if s.loadInbounds != nil {
		return s.loadInbounds()
	}
	return s.inboundService.GetAllInbounds()
}

func (s *DiagnosticsService) hosts() ([]*model.Host, error) {
	if s.loadHosts != nil {
		return s.loadHosts()
	}
	return s.hostService.GetRawHosts()
}

func (s *DiagnosticsService) isXrayRunning() bool {
	if s.xrayRunning != nil {
		return s.xrayRunning()
	}
	return s.xrayService.IsXrayRunning()
}

// normalizeListenAddr turns an inbound/host listen value into an address this
// process can dial/bind locally. Wildcards become loopback for dialing; for
// the UDP bind probe the wildcard itself is kept (see udpListening).
func dialableListen(listen string) (string, bool) {
	listen = strings.TrimSpace(listen)
	switch listen {
	case "", "0.0.0.0":
		return "127.0.0.1", true
	case "::", "::0":
		return "::1", true
	}
	if ip := net.ParseIP(listen); ip != nil {
		return listen, true
	}
	return "", false // unix socket path or hostname: not locally dialable
}

// tcpListening reports whether a TCP connect to addr:port succeeds.
func (s *DiagnosticsService) tcpListening(ctx context.Context, addr string, port int) bool {
	cctx, cancel := context.WithTimeout(ctx, diagDialTimeout)
	defer cancel()
	conn, err := s.dial(cctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// udpListening infers UDP occupancy by trying to bind the port: success means
// the port was free (nothing listening), "address already in use" means a
// listener holds it. Any other error is inconclusive → known=false. The bind
// is released immediately; the tiny race window is acceptable for a manual
// diagnostic and is documented in the result method.
func (s *DiagnosticsService) udpListening(listen string, port int) (listening, known bool) {
	addr := strings.TrimSpace(listen)
	switch addr {
	case "":
		addr = "0.0.0.0"
	}
	if net.ParseIP(addr) == nil {
		return false, false
	}
	pc, err := s.packetListen("udp", net.JoinHostPort(addr, strconv.Itoa(port)))
	if err == nil {
		_ = pc.Close()
		return false, true
	}
	if errors.Is(err, net.ErrClosed) || strings.Contains(err.Error(), "address already in use") {
		return true, true
	}
	return false, false
}

// ---------- 14: public IP ----------

type PublicIPResult struct {
	IP        string `json:"ip"`
	Source    string `json:"source"` // echo-service URL host, or "local-interface"
	FromCache bool   `json:"fromCache"`
	CheckedAt string `json:"checkedAt"`
}

var publicIPCache struct {
	sync.Mutex
	result  *PublicIPResult
	expires time.Time
}

// PublicIP tries the echo services in order (3s each), caches a hit for
// 5 minutes process-wide, and falls back to the local outbound interface
// address (UDP "dial" to a public resolver — no packet is sent).
func (s *DiagnosticsService) PublicIP(ctx context.Context, force bool) (*PublicIPResult, error) {
	if !force {
		publicIPCache.Lock()
		if publicIPCache.result != nil && s.clock().Before(publicIPCache.expires) {
			cached := *publicIPCache.result
			cached.FromCache = true
			publicIPCache.Unlock()
			return &cached, nil
		}
		publicIPCache.Unlock()
	}

	endpoints := s.publicIPEndpts
	if endpoints == nil {
		endpoints = defaultPublicIPEndpoints
	}
	var lastErr error
	for _, ep := range endpoints {
		ip, err := s.fetchEchoIP(ctx, ep)
		if err != nil {
			lastErr = err
			continue
		}
		res := &PublicIPResult{IP: ip, Source: echoSourceName(ep), CheckedAt: s.clock().UTC().Format(time.RFC3339)}
		publicIPCache.Lock()
		publicIPCache.result = res
		publicIPCache.expires = s.clock().Add(diagPublicIPTTL)
		publicIPCache.Unlock()
		return res, nil
	}

	if ip := localOutboundIP(); ip != "" {
		// Not cached: an interface address may change and is not the public IP.
		return &PublicIPResult{IP: ip, Source: "local-interface", CheckedAt: s.clock().UTC().Format(time.RFC3339)}, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no public IP endpoint configured")
	}
	return nil, fmt.Errorf("public ip detection failed: %w", lastErr)
}

func echoSourceName(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		return u.Host
	}
	return endpoint
}

func (s *DiagnosticsService) fetchEchoIP(ctx context.Context, endpoint string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, diagProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", diagUserAgent)
	resp, err := s.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: HTTP %d", endpoint, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	ip := net.ParseIP(strings.TrimSpace(string(body)))
	if ip == nil {
		return "", fmt.Errorf("%s: response is not an IP address", endpoint)
	}
	return ip.String(), nil
}

func localOutboundIP() string {
	conn, err := net.DialTimeout("udp", "8.8.8.8:80", diagProbeTimeout)
	if err != nil {
		return ""
	}
	defer conn.Close()
	if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok && udpAddr.IP != nil {
		return udpAddr.IP.String()
	}
	return ""
}

// ---------- 12: DNS check ----------

type DNSCheckResult struct {
	Domain         string   `json:"domain"`
	RecordsA       []string `json:"recordsA"`
	RecordsAAAA    []string `json:"recordsAAAA"`
	PublicIP       string   `json:"publicIp"`
	PublicIPSource string   `json:"publicIpSource"`
	Matches        bool     `json:"matches"`
	// Verdict is a stable code: match | mismatch | no_records | resolve_error
	Verdict   string `json:"verdict"`
	Error     string `json:"error,omitempty"`
	CheckedAt string `json:"checkedAt"`
}

// normalizeDomain accepts a bare domain or a pasted URL/host:port and returns
// the bare host, or "" when it cannot be one.
func normalizeDomain(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return ""
		}
		raw = u.Host
	}
	raw = strings.Split(raw, "/")[0]
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.Trim(raw, "[]")
	raw = strings.TrimSuffix(raw, ".")
	if raw == "" || strings.ContainsAny(raw, " \t_") {
		return ""
	}
	return strings.ToLower(raw)
}

func (s *DiagnosticsService) DNSCheck(ctx context.Context, rawDomain string) (*DNSCheckResult, error) {
	domain := normalizeDomain(rawDomain)
	if domain == "" {
		return nil, errors.New("invalid domain")
	}
	res := &DNSCheckResult{
		Domain: domain, RecordsA: []string{}, RecordsAAAA: []string{},
		CheckedAt: s.clock().UTC().Format(time.RFC3339),
	}

	var addrs []net.IPAddr
	if ip := net.ParseIP(domain); ip != nil {
		addrs = []net.IPAddr{{IP: ip}}
	} else {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var err error
		addrs, err = s.lookup().LookupIPAddr(cctx, domain)
		if err != nil {
			res.Verdict = "resolve_error"
			res.Error = err.Error()
			return res, nil
		}
	}
	seen := map[string]bool{}
	for _, a := range addrs {
		ip := a.IP.String()
		if seen[ip] {
			continue
		}
		seen[ip] = true
		if a.IP.To4() != nil {
			res.RecordsA = append(res.RecordsA, ip)
		} else {
			res.RecordsAAAA = append(res.RecordsAAAA, ip)
		}
	}
	sort.Strings(res.RecordsA)
	sort.Strings(res.RecordsAAAA)

	if pub, err := s.PublicIP(ctx, false); err == nil && pub != nil {
		res.PublicIP = pub.IP
		res.PublicIPSource = pub.Source
	}
	switch {
	case len(res.RecordsA)+len(res.RecordsAAAA) == 0:
		res.Verdict = "no_records"
	case res.PublicIP != "" && seen[res.PublicIP]:
		res.Matches = true
		res.Verdict = "match"
	default:
		res.Verdict = "mismatch"
	}
	return res, nil
}

// ---------- 24: external port check (best effort, honest labels) ----------

type PortCheckResult struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // tcp | udp
	// ListeningLocal: yes | no | unknown (UDP bind-probe inference)
	ListeningLocal string `json:"listeningLocal"`
	PublicIP       string `json:"publicIp,omitempty"`
	// ReachableViaPublicIP is nil when it could not be determined (hairpin
	// NAT failure from inside proves nothing about the outside view).
	ReachableViaPublicIP *bool `json:"reachableViaPublicIp"`
	// Verdict codes: listening_and_reachable_via_public_ip |
	// listening_public_unknown | not_listening | unknown
	Verdict   string `json:"verdict"`
	Method    string `json:"method"`
	CheckedAt string `json:"checkedAt"`
}

func (s *DiagnosticsService) CheckPort(ctx context.Context, port int, protocol string) (*PortCheckResult, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if protocol == "" {
		protocol = "tcp"
	}
	if protocol != "tcp" && protocol != "udp" {
		return nil, errors.New("protocol must be tcp or udp")
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("port out of range")
	}
	res := &PortCheckResult{
		Port: port, Protocol: protocol, ListeningLocal: "unknown",
		Method:    "local listen probe + connect via public IP (hairpin); a failed hairpin connect does not prove the port is closed from outside",
		CheckedAt: s.clock().UTC().Format(time.RFC3339),
	}

	if protocol == "tcp" {
		if s.tcpListening(ctx, "127.0.0.1", port) || s.tcpListening(ctx, "::1", port) {
			res.ListeningLocal = "yes"
		} else {
			res.ListeningLocal = "no"
		}
	} else if listening, known := s.udpListening("", port); known {
		if listening {
			res.ListeningLocal = "yes"
		} else {
			res.ListeningLocal = "no"
		}
	}

	if pub, err := s.PublicIP(ctx, false); err == nil && pub != nil && pub.Source != "local-interface" {
		res.PublicIP = pub.IP
		if protocol == "tcp" {
			reachable := s.tcpListening(ctx, pub.IP, port)
			// Only a success is meaningful; failure may be hairpin NAT.
			if reachable {
				res.ReachableViaPublicIP = &reachable
			}
		}
	}

	switch {
	case res.ListeningLocal == "no":
		res.Verdict = "not_listening"
	case res.ListeningLocal == "yes" && res.ReachableViaPublicIP != nil && *res.ReachableViaPublicIP:
		res.Verdict = "listening_and_reachable_via_public_ip"
	case res.ListeningLocal == "yes":
		res.Verdict = "listening_public_unknown"
	default:
		res.Verdict = "unknown"
	}
	return res, nil
}

// ---------- 2 (+9): health check ----------

type HealthIssue struct {
	Code      string            `json:"code"`
	Severity  string            `json:"severity"` // error | warning | info
	InboundID int               `json:"inboundId,omitempty"`
	HostID    int               `json:"hostId,omitempty"`
	Params    map[string]string `json:"params,omitempty"`
}

type HealthInboundStatus struct {
	InboundID int    `json:"inboundId"`
	Remark    string `json:"remark"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	Enable    bool   `json:"enable"`
	OnNode    bool   `json:"onNode"`
	Transport string `json:"transport"` // tcp | udp | tcp+udp
	// Listening: yes | no | partial | unknown | skipped (disabled/node/unix)
	Listening string `json:"listening"`
	HostCount int    `json:"hostCount"`
}

type HealthSubStatus struct {
	Enabled     bool   `json:"enabled"`
	Port        int    `json:"port"`
	Listening   string `json:"listening"` // yes | no | skipped
	URIBase     string `json:"uriBase"`
	URIValid    bool   `json:"uriValid"`
	HTTPStatus  int    `json:"httpStatus,omitempty"` // local GET of the sub path; 0 = no response
	SelfTestURL string `json:"selfTestUrl,omitempty"`
}

type HealthResult struct {
	CheckedAt   string                `json:"checkedAt"`
	XrayRunning bool                  `json:"xrayRunning"`
	Issues      []HealthIssue         `json:"issues"`
	Inbounds    []HealthInboundStatus `json:"inbounds"`
	Sub         HealthSubStatus       `json:"sub"`
	Summary     map[string]int        `json:"summary"` // error/warning/info counts
}

// HealthCheck inspects every inbound/host pair plus xray and the subscription
// server. requestHost is the panel request's Host, used to build the sub URI
// base exactly as client links do. Issues carry codes + params only.
func (s *DiagnosticsService) HealthCheck(ctx context.Context, requestHost string) (*HealthResult, error) {
	inbounds, err := s.inbounds()
	if err != nil {
		return nil, err
	}
	hosts, err := s.hosts()
	if err != nil {
		return nil, err
	}
	res := &HealthResult{
		CheckedAt:   s.clock().UTC().Format(time.RFC3339),
		XrayRunning: s.isXrayRunning(),
		Issues:      []HealthIssue{},
		Inbounds:    []HealthInboundStatus{},
		Summary:     map[string]int{"error": 0, "warning": 0, "info": 0},
	}
	add := func(code, severity string, inboundID, hostID int, params map[string]string) {
		res.Issues = append(res.Issues, HealthIssue{Code: code, Severity: severity, InboundID: inboundID, HostID: hostID, Params: params})
		res.Summary[severity]++
	}

	byID := make(map[int]*model.Inbound, len(inbounds))
	hostsByInbound := map[int][]*model.Host{}
	for _, ib := range inbounds {
		byID[ib.Id] = ib
	}
	for _, h := range hosts {
		hostsByInbound[h.InboundId] = append(hostsByInbound[h.InboundId], h)
	}

	anyEnabledLocal := false
	for _, ib := range inbounds {
		if ib.Enable && ib.NodeID == nil {
			anyEnabledLocal = true
		}
	}
	if !res.XrayRunning {
		severity := "warning"
		if anyEnabledLocal {
			severity = "error"
		}
		add("xray_not_running", severity, 0, 0, nil)
	}

	for _, ib := range inbounds {
		bits := inboundTransports(ib.Protocol, ib.StreamSettings, ib.Settings)
		st := HealthInboundStatus{
			InboundID: ib.Id, Remark: ib.Remark, Protocol: string(ib.Protocol),
			Port: ib.Port, Enable: ib.Enable, OnNode: ib.NodeID != nil,
			Transport: transportName(bits), Listening: "skipped",
			HostCount: len(hostsByInbound[ib.Id]),
		}
		params := map[string]string{"remark": ib.Remark, "port": strconv.Itoa(ib.Port), "protocol": string(ib.Protocol)}

		if ib.Enable && ib.NodeID == nil {
			st.Listening = s.checkInboundListening(ctx, ib, bits, add, params)
		} else if ib.Enable && ib.NodeID != nil {
			add("inbound_on_node_not_checked", "info", ib.Id, 0, params)
		}

		// Item 9: enabled inbound with no host → clients get no usable
		// address from subscription links.
		if ib.Enable {
			ibHosts := hostsByInbound[ib.Id]
			switch {
			case len(ibHosts) == 0:
				add("inbound_no_host", "warning", ib.Id, 0, params)
			case allHostsDisabled(ibHosts):
				add("inbound_hosts_all_disabled", "warning", ib.Id, 0, params)
			}
		}
		res.Inbounds = append(res.Inbounds, st)
	}

	for _, h := range hosts {
		params := map[string]string{"remark": h.Remark, "address": h.Address}
		ib, ok := byID[h.InboundId]
		switch {
		case !ok:
			add("host_inbound_missing", "error", h.InboundId, h.Id, params)
		case !ib.Enable && !h.IsDisabled:
			add("host_inbound_disabled", "warning", h.InboundId, h.Id, params)
		}
		if !h.IsDisabled && strings.TrimSpace(h.Address) == "" {
			add("host_address_empty", "error", h.InboundId, h.Id, params)
		}
	}

	res.Sub = s.checkSub(ctx, requestHost, add)
	return res, nil
}

func transportName(bits transportBits) string {
	switch bits {
	case transportTCP | transportUDP:
		return "tcp+udp"
	case transportUDP:
		return "udp"
	default:
		return "tcp"
	}
}

func allHostsDisabled(hosts []*model.Host) bool {
	for _, h := range hosts {
		if !h.IsDisabled {
			return false
		}
	}
	return len(hosts) > 0
}

// checkInboundListening probes the local listen socket(s) and records issues;
// returns the listening verdict for the status row.
func (s *DiagnosticsService) checkInboundListening(ctx context.Context, ib *model.Inbound, bits transportBits, add func(string, string, int, int, map[string]string), params map[string]string) string {
	if ib.Port < 1 || ib.Port > 65535 {
		add("inbound_port_invalid", "error", ib.Id, 0, params)
		return "unknown"
	}
	addr, dialable := dialableListen(ib.Listen)
	if !dialable {
		add("inbound_listen_not_checked", "info", ib.Id, 0, params)
		return "unknown"
	}
	checked, up := 0, 0
	if bits&transportTCP != 0 {
		checked++
		if s.tcpListening(ctx, addr, ib.Port) {
			up++
		} else {
			p := cloneParams(params)
			p["transport"] = "tcp"
			add("inbound_not_listening", "error", ib.Id, 0, p)
		}
	}
	if bits&transportUDP != 0 {
		if listening, known := s.udpListening(ib.Listen, ib.Port); known {
			checked++
			if listening {
				up++
			} else {
				p := cloneParams(params)
				p["transport"] = "udp"
				add("inbound_not_listening", "error", ib.Id, 0, p)
			}
		} else {
			p := cloneParams(params)
			p["transport"] = "udp"
			add("inbound_udp_listen_unknown", "info", ib.Id, 0, p)
		}
	}
	switch {
	case checked == 0:
		return "unknown"
	case up == checked:
		return "yes"
	case up == 0:
		return "no"
	default:
		return "partial"
	}
}

func cloneParams(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

// checkSub verifies the subscription server: enabled flag, port listening,
// URI base form, and a local HTTP GET of the sub path (any HTTP status proves
// the server answers; a probe username that cannot exist is used).
func (s *DiagnosticsService) checkSub(ctx context.Context, requestHost string, add func(string, string, int, int, map[string]string)) HealthSubStatus {
	var enabled bool
	var port int
	var listen, subPath, uriBase string
	if s.loadSub != nil {
		enabled, port, listen, subPath, uriBase = s.loadSub(requestHost)
	} else {
		enabled, _ = s.settingService.GetSubEnable()
		port, _ = s.settingService.GetSubPort()
		listen, _ = s.settingService.GetSubListen()
		subPath, _ = s.settingService.GetSubPath()
		uriBase = s.settingService.BuildSubURIBase(requestHost)
	}
	st := HealthSubStatus{Enabled: enabled, Port: port, Listening: "skipped"}
	if !enabled {
		add("sub_disabled", "info", 0, 0, nil)
		return st
	}

	st.URIBase = uriBase
	if u, err := url.Parse(st.URIBase); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		st.URIValid = true
	} else {
		add("sub_uri_invalid", "error", 0, 0, map[string]string{"uriBase": st.URIBase})
	}

	addr, dialable := dialableListen(listen)
	if !dialable || port < 1 || port > 65535 {
		add("sub_listen_not_checked", "info", 0, 0, map[string]string{"port": strconv.Itoa(port)})
		return st
	}
	if s.tcpListening(ctx, addr, port) {
		st.Listening = "yes"
	} else {
		st.Listening = "no"
		add("sub_not_listening", "error", 0, 0, map[string]string{"port": strconv.Itoa(port)})
		return st
	}

	// Self-test GET against the local listener. TLS here is the panel's own
	// sub cert (often self-signed / for another name), so verification is
	// skipped for this loopback probe only.
	scheme := "http"
	if u, err := url.Parse(st.URIBase); err == nil && u.Scheme == "https" && strings.Contains(st.URIBase, ":"+strconv.Itoa(port)) {
		scheme = "https"
	}
	path := "/" + strings.Trim(subPath, "/") + "/diagnostics-self-test"
	st.SelfTestURL = scheme + "://" + net.JoinHostPort(addr, strconv.Itoa(port)) + path
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // loopback self-test only
		},
	}
	if s.httpClient != nil {
		client = s.httpClient
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, st.SelfTestURL, nil)
	if err != nil {
		return st
	}
	req.Header.Set("User-Agent", diagUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		add("sub_self_test_failed", "warning", 0, 0, map[string]string{"error": err.Error()})
		return st
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	st.HTTPStatus = resp.StatusCode
	return st
}

// ---------- 5: speed test (server throughput + per-inbound latency rank) ----------

type ThroughputResult struct {
	Direction  string  `json:"direction"` // download | upload
	Bytes      int64   `json:"bytes"`
	DurationMs int64   `json:"durationMs"`
	Mbps       float64 `json:"mbps"`
	Error      string  `json:"error,omitempty"`
}

type InboundLatency struct {
	Rank           int    `json:"rank"`
	InboundID      int    `json:"inboundId"`
	Remark         string `json:"remark"`
	Protocol       string `json:"protocol"`
	Address        string `json:"address"`
	Port           int    `json:"port"`
	TargetSource   string `json:"targetSource"` // host | public-ip
	Transport      string `json:"transport"`
	Reachable      bool   `json:"reachable"`
	TCPLatencyMs   int64  `json:"tcpLatencyMs,omitempty"`
	TLSHandshakeMs int64  `json:"tlsHandshakeMs,omitempty"`
	// ErrorCode: "" | connect_failed | udp_not_measurable | no_target
	ErrorCode string `json:"errorCode,omitempty"`
}

type SpeedTestResult struct {
	CheckedAt string             `json:"checkedAt"`
	Method    string             `json:"method"`
	Server    []ThroughputResult `json:"server,omitempty"`
	Inbounds  []InboundLatency   `json:"inbounds"`
}

// SpeedTest measures (a) this server's own download/upload throughput once
// against Cloudflare's speed endpoints (capped transfers) and (b) TCP
// connect + optional TLS handshake latency from this server to each enabled
// inbound's host address:port, ranked fastest first. It does NOT measure
// throughput through each inbound — that would need a real client — and the
// method string says so.
func (s *DiagnosticsService) SpeedTest(ctx context.Context, includeThroughput bool) (*SpeedTestResult, error) {
	inbounds, err := s.inbounds()
	if err != nil {
		return nil, err
	}
	hosts, err := s.hosts()
	if err != nil {
		return nil, err
	}
	res := &SpeedTestResult{
		CheckedAt: s.clock().UTC().Format(time.RFC3339),
		Method: "server throughput via speed.cloudflare.com __down/__up (capped 10MiB down / 5MiB up); " +
			"per-inbound rank is TCP connect latency (+TLS handshake where security=tls/reality) from this server to the host address:port — not throughput through the inbound",
		Inbounds: []InboundLatency{},
	}

	if includeThroughput {
		res.Server = []ThroughputResult{s.measureDownload(ctx), s.measureUpload(ctx)}
	}

	hostsByInbound := map[int][]*model.Host{}
	for _, h := range hosts {
		if !h.IsDisabled {
			hostsByInbound[h.InboundId] = append(hostsByInbound[h.InboundId], h)
		}
	}
	publicIP := ""
	if pub, err := s.PublicIP(ctx, false); err == nil && pub != nil {
		publicIP = pub.IP
	}

	type job struct {
		idx int
		ib  *model.Inbound
	}
	var jobs []job
	for _, ib := range inbounds {
		if !ib.Enable {
			continue
		}
		res.Inbounds = append(res.Inbounds, InboundLatency{
			InboundID: ib.Id, Remark: ib.Remark, Protocol: string(ib.Protocol),
			Transport: transportName(inboundTransports(ib.Protocol, ib.StreamSettings, ib.Settings)),
		})
		jobs = append(jobs, job{idx: len(res.Inbounds) - 1, ib: ib})
	}

	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(j job) {
			defer wg.Done()
			defer func() { <-sem }()
			res.Inbounds[j.idx] = s.probeInboundLatency(ctx, j.ib, hostsByInbound[j.ib.Id], publicIP, res.Inbounds[j.idx])
		}(j)
	}
	wg.Wait()

	sort.SliceStable(res.Inbounds, func(i, j int) bool {
		a, b := res.Inbounds[i], res.Inbounds[j]
		if a.Reachable != b.Reachable {
			return a.Reachable
		}
		return a.TCPLatencyMs < b.TCPLatencyMs
	})
	for i := range res.Inbounds {
		res.Inbounds[i].Rank = i + 1
	}
	return res, nil
}

func (s *DiagnosticsService) probeInboundLatency(ctx context.Context, ib *model.Inbound, hosts []*model.Host, publicIP string, out InboundLatency) InboundLatency {
	bits := inboundTransports(ib.Protocol, ib.StreamSettings, ib.Settings)
	if bits&transportTCP == 0 {
		out.ErrorCode = "udp_not_measurable"
		return out
	}
	// First usable host wins; otherwise fall back to the public IP.
	var host *model.Host
	for _, h := range hosts {
		if strings.TrimSpace(h.Address) != "" {
			host = h
			break
		}
	}
	security := streamSecurity(ib.StreamSettings)
	sni := ""
	switch {
	case host != nil:
		out.Address = strings.TrimSpace(host.Address)
		out.Port = host.Port
		if out.Port <= 0 {
			out.Port = ib.Port
		}
		out.TargetSource = "host"
		if host.Security != "" && host.Security != "same" {
			security = host.Security
		}
		sni = host.Sni
		if sni == "" && len(host.Snis) > 0 {
			sni = host.Snis[0]
		}
	case publicIP != "":
		out.Address = publicIP
		out.Port = ib.Port
		out.TargetSource = "public-ip"
	default:
		out.ErrorCode = "no_target"
		return out
	}
	if sni == "" && net.ParseIP(out.Address) == nil {
		sni = out.Address
	}

	cctx, cancel := context.WithTimeout(ctx, diagProbeTimeout)
	defer cancel()
	start := time.Now()
	conn, err := s.dial(cctx, "tcp", net.JoinHostPort(out.Address, strconv.Itoa(out.Port)))
	if err != nil {
		out.ErrorCode = "connect_failed"
		return out
	}
	out.TCPLatencyMs = max(time.Since(start).Milliseconds(), 1)
	out.Reachable = true
	defer conn.Close()

	if security == "tls" || security == "reality" {
		_ = conn.SetDeadline(time.Now().Add(diagProbeTimeout))
		tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true, ServerName: sni}) // latency probe only
		hsStart := time.Now()
		if err := tlsConn.HandshakeContext(cctx); err == nil {
			out.TLSHandshakeMs = max(time.Since(hsStart).Milliseconds(), 1)
		}
		_ = tlsConn.Close()
	}
	return out
}

func streamSecurity(streamSettings string) string {
	var ss struct {
		Security string `json:"security"`
	}
	_ = json.Unmarshal([]byte(streamSettings), &ss)
	return ss.Security
}

func (s *DiagnosticsService) speedBase() string {
	if s.speedBaseURL != "" {
		return strings.TrimRight(s.speedBaseURL, "/")
	}
	return defaultSpeedBase
}

func (s *DiagnosticsService) measureDownload(ctx context.Context) ThroughputResult {
	out := ThroughputResult{Direction: "download"}
	cctx, cancel := context.WithTimeout(ctx, diagSpeedTimeout)
	defer cancel()
	url := fmt.Sprintf("%s/__down?bytes=%d", s.speedBase(), diagSpeedDownCap)
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	req.Header.Set("User-Agent", diagUserAgent)
	start := time.Now()
	resp, err := s.client().Do(req)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		out.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return out
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, diagSpeedDownCap))
	elapsed := time.Since(start)
	out.Bytes = n
	out.DurationMs = elapsed.Milliseconds()
	if err != nil {
		out.Error = err.Error()
	}
	if elapsed > 0 && n > 0 {
		out.Mbps = float64(n) * 8 / elapsed.Seconds() / 1e6
	}
	return out
}

type zeroReader struct{ remaining int64 }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > z.remaining {
		n = z.remaining
	}
	for i := range p[:n] {
		p[i] = 0
	}
	z.remaining -= n
	return int(n), nil
}

func (s *DiagnosticsService) measureUpload(ctx context.Context) ThroughputResult {
	out := ThroughputResult{Direction: "upload"}
	cctx, cancel := context.WithTimeout(ctx, diagSpeedTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, s.speedBase()+"/__up", &zeroReader{remaining: diagSpeedUpCap})
	if err != nil {
		out.Error = err.Error()
		return out
	}
	req.ContentLength = diagSpeedUpCap
	req.Header.Set("User-Agent", diagUserAgent)
	req.Header.Set("Content-Type", "application/octet-stream")
	start := time.Now()
	resp, err := s.client().Do(req)
	elapsed := time.Since(start)
	out.DurationMs = elapsed.Milliseconds()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		out.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return out
	}
	out.Bytes = diagSpeedUpCap
	if elapsed > 0 {
		out.Mbps = float64(diagSpeedUpCap) * 8 / elapsed.Seconds() / 1e6
	}
	return out
}
