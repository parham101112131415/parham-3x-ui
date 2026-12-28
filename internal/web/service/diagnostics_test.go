package service

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func resetPublicIPCache() {
	publicIPCache.Lock()
	publicIPCache.result = nil
	publicIPCache.expires = time.Time{}
	publicIPCache.Unlock()
}

func TestDiagnosticsPublicIPAndCache(t *testing.T) {
	resetPublicIPCache()
	defer resetPublicIPCache()
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, "203.0.113.7\n")
	}))
	defer srv.Close()
	s := &DiagnosticsService{publicIPEndpts: []string{srv.URL}}
	res, err := s.PublicIP(context.Background(), false)
	if err != nil || res.IP != "203.0.113.7" || res.FromCache {
		t.Fatalf("first: %+v err=%v", res, err)
	}
	res, err = s.PublicIP(context.Background(), false)
	if err != nil || !res.FromCache || hits != 1 {
		t.Fatalf("cached: %+v hits=%d err=%v", res, hits, err)
	}
	if _, err = s.PublicIP(context.Background(), true); err != nil || hits != 2 {
		t.Fatalf("forced: hits=%d err=%v", hits, err)
	}
}

func TestDiagnosticsPublicIPFallsThroughBadEndpoint(t *testing.T) {
	resetPublicIPCache()
	defer resetPublicIPCache()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not-an-ip")
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "198.51.100.9")
	}))
	defer good.Close()
	s := &DiagnosticsService{publicIPEndpts: []string{bad.URL, good.URL}}
	res, err := s.PublicIP(context.Background(), false)
	if err != nil || res.IP != "198.51.100.9" {
		t.Fatalf("%+v err=%v", res, err)
	}
}

type fakeResolver struct{ addrs []net.IPAddr }

func (f fakeResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f.addrs, nil
}

func TestDiagnosticsDNSCheckMatchAndMismatch(t *testing.T) {
	resetPublicIPCache()
	defer resetPublicIPCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "203.0.113.7")
	}))
	defer srv.Close()
	s := &DiagnosticsService{
		publicIPEndpts: []string{srv.URL},
		resolver: fakeResolver{addrs: []net.IPAddr{
			{IP: net.ParseIP("203.0.113.7")},
			{IP: net.ParseIP("2001:db8::1")},
		}},
	}
	res, err := s.DNSCheck(context.Background(), "https://Sub.Example.com:8443/path")
	if err != nil || res.Domain != "sub.example.com" || !res.Matches || res.Verdict != "match" ||
		len(res.RecordsA) != 1 || len(res.RecordsAAAA) != 1 {
		t.Fatalf("match: %+v err=%v", res, err)
	}
	s.resolver = fakeResolver{addrs: []net.IPAddr{{IP: net.ParseIP("192.0.2.1")}}}
	res, err = s.DNSCheck(context.Background(), "sub.example.com")
	if err != nil || res.Matches || res.Verdict != "mismatch" {
		t.Fatalf("mismatch: %+v err=%v", res, err)
	}
	if _, err = s.DNSCheck(context.Background(), "  "); err == nil {
		t.Fatal("empty domain must error")
	}
}

func TestDiagnosticsPortCheckTCPAndUDP(t *testing.T) {
	resetPublicIPCache()
	defer resetPublicIPCache()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	// No echo endpoints → public IP unknown/local; verdict stays honest.
	s := &DiagnosticsService{publicIPEndpts: []string{}}
	res, err := s.CheckPort(context.Background(), port, "tcp")
	if err != nil || res.ListeningLocal != "yes" || res.Verdict != "listening_public_unknown" || res.ReachableViaPublicIP != nil {
		t.Fatalf("tcp listening: %+v err=%v", res, err)
	}
	res, err = s.CheckPort(context.Background(), port, "udp")
	if err != nil || res.ListeningLocal != "no" || res.Verdict != "not_listening" {
		t.Fatalf("udp free: %+v err=%v", res, err)
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	udpPort := pc.LocalAddr().(*net.UDPAddr).Port
	// Bind-probe targets the wildcard; a loopback-only UDP socket still
	// conflicts with a 0.0.0.0 bind on Linux.
	res, err = s.CheckPort(context.Background(), udpPort, "udp")
	if err != nil || res.ListeningLocal != "yes" {
		t.Fatalf("udp listening: %+v err=%v", res, err)
	}
	if _, err = s.CheckPort(context.Background(), 0, "tcp"); err == nil {
		t.Fatal("port 0 must error")
	}
	if _, err = s.CheckPort(context.Background(), 443, "sctp"); err == nil {
		t.Fatal("bad protocol must error")
	}
}

func TestDiagnosticsHealthCheckIssues(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	livePort := ln.Addr().(*net.TCPAddr).Port

	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer subSrv.Close()
	subPort, _ := strconv.Atoi(strings.Split(subSrv.Listener.Addr().String(), ":")[1])

	inbounds := []*model.Inbound{
		{Id: 1, Remark: "live-no-host", Enable: true, Port: livePort, Protocol: model.VLESS, Listen: "127.0.0.1"},
		{Id: 2, Remark: "dead", Enable: true, Port: livePort, Protocol: model.VLESS, Listen: "127.0.0.2"},
		{Id: 3, Remark: "disabled", Enable: false, Port: 12345, Protocol: model.VLESS},
	}
	hosts := []*model.Host{
		{Id: 10, InboundId: 2, Remark: "empty-addr", Address: ""},
		{Id: 11, InboundId: 3, Remark: "on-disabled", Address: "cdn.example.com"},
		{Id: 12, InboundId: 999, Remark: "orphan", Address: "x.example.com"},
	}
	s := &DiagnosticsService{
		loadInbounds: func() ([]*model.Inbound, error) { return inbounds, nil },
		loadHosts:    func() ([]*model.Host, error) { return hosts, nil },
		xrayRunning:  func() bool { return false },
		loadSub: func(string) (bool, int, string, string, string) {
			return true, subPort, "127.0.0.1", "/sub/", "http://panel.example.com:" + strconv.Itoa(subPort)
		},
	}
	res, err := s.HealthCheck(context.Background(), "panel.example.com")
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]int{}
	for _, is := range res.Issues {
		codes[is.Code]++
	}
	for _, want := range []string{
		"xray_not_running", "inbound_no_host", "inbound_not_listening",
		"host_address_empty", "host_inbound_disabled", "host_inbound_missing",
	} {
		if codes[want] != 1 {
			t.Fatalf("code %s count=%d, all=%v", want, codes[want], codes)
		}
	}
	if res.Inbounds[0].Listening != "yes" || res.Inbounds[1].Listening != "no" || res.Inbounds[2].Listening != "skipped" {
		t.Fatalf("listening verdicts: %+v", res.Inbounds)
	}
	if res.Sub.Listening != "yes" || !res.Sub.URIValid || res.Sub.HTTPStatus != http.StatusNotFound {
		t.Fatalf("sub status: %+v", res.Sub)
	}
	if res.Summary["error"] == 0 || res.Summary["warning"] == 0 {
		t.Fatalf("summary: %v", res.Summary)
	}
}

func TestDiagnosticsSpeedTestThroughputAndRanking(t *testing.T) {
	resetPublicIPCache()
	defer resetPublicIPCache()
	var upBytes int64
	speedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/__down"):
			_, _ = w.Write(make([]byte, 1<<20))
		case strings.HasPrefix(r.URL.Path, "/__up"):
			upBytes, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		default:
			fmt.Fprint(w, "203.0.113.7")
		}
	}))
	defer speedSrv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	livePort := ln.Addr().(*net.TCPAddr).Port

	inbounds := []*model.Inbound{
		{Id: 1, Remark: "reachable", Enable: true, Port: livePort, Protocol: model.VLESS},
		{Id: 2, Remark: "udp-only", Enable: true, Port: 51820, Protocol: model.WireGuard},
		{Id: 3, Remark: "disabled", Enable: false, Port: livePort, Protocol: model.VLESS},
	}
	hosts := []*model.Host{{Id: 10, InboundId: 1, Remark: "h", Address: "127.0.0.1", Port: livePort}}
	s := &DiagnosticsService{
		loadInbounds:   func() ([]*model.Inbound, error) { return inbounds, nil },
		loadHosts:      func() ([]*model.Host, error) { return hosts, nil },
		speedBaseURL:   speedSrv.URL,
		publicIPEndpts: []string{speedSrv.URL + "/ip"},
	}
	res, err := s.SpeedTest(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Server) != 2 || res.Server[0].Bytes != 1<<20 || res.Server[0].Mbps <= 0 ||
		res.Server[1].Bytes != diagSpeedUpCap || upBytes != diagSpeedUpCap {
		t.Fatalf("throughput: %+v upBytes=%d", res.Server, upBytes)
	}
	if len(res.Inbounds) != 2 || res.Inbounds[0].InboundID != 1 || !res.Inbounds[0].Reachable ||
		res.Inbounds[0].Rank != 1 || res.Inbounds[1].ErrorCode != "udp_not_measurable" {
		t.Fatalf("ranking: %+v", res.Inbounds)
	}
}

func TestDiagnosticsSpeedTestThroughputFailureIsGraceful(t *testing.T) {
	resetPublicIPCache()
	defer resetPublicIPCache()
	s := &DiagnosticsService{
		loadInbounds:   func() ([]*model.Inbound, error) { return nil, nil },
		loadHosts:      func() ([]*model.Host, error) { return nil, nil },
		speedBaseURL:   "http://127.0.0.1:1",
		publicIPEndpts: []string{},
	}
	res, err := s.SpeedTest(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tp := range res.Server {
		if tp.Error == "" {
			t.Fatalf("expected graceful error, got %+v", tp)
		}
	}
}

func TestRealitySortRecommendedFlag(t *testing.T) {
	results := []*RealityScanResult{
		{Target: "slow:443", Feasible: true, LatencyMs: 300},
		{Target: "infeasible-fast:443", Feasible: false, LatencyMs: 10},
		{Target: "best:443", Feasible: true, LatencyMs: 50},
		{Target: "unmeasured:443", Feasible: true, LatencyMs: 0},
	}
	sortRealityResults(results)
	if results[0].Target != "best:443" || !results[0].Recommended {
		t.Fatalf("best first + recommended: %+v", results[0])
	}
	for _, r := range results[1:] {
		if r.Recommended {
			t.Fatalf("only one recommended: %+v", r)
		}
	}
	if results[len(results)-1].Target != "infeasible-fast:443" {
		t.Fatalf("infeasible last: %+v", results)
	}

	none := []*RealityScanResult{{Target: "x:443", Feasible: false, LatencyMs: 5}}
	sortRealityResults(none)
	if none[0].Recommended {
		t.Fatal("no feasible result → none recommended")
	}
}
