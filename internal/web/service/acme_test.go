package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
)

func TestNormalizeAcmeDomain(t *testing.T) {
	valid := map[string]string{
		"panel.example.com":   "panel.example.com",
		" Panel.Example.COM ": "panel.example.com",
		"a.b.co":              "a.b.co",
		"panel.example.com.":  "panel.example.com",
	}
	for in, want := range valid {
		got, err := NormalizeAcmeDomain(in)
		if err != nil || got != want {
			t.Errorf("NormalizeAcmeDomain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	invalid := []string{"", "localhost", "*.example.com", "https://panel.example.com",
		"panel.example.com:2053", "panel.example.com/parham", "1.2.3.4", "-bad.example.com",
		"bad-.example.com", "exa mple.com", "example..com"}
	for _, in := range invalid {
		if got, err := NormalizeAcmeDomain(in); err == nil {
			t.Errorf("NormalizeAcmeDomain(%q) = %q, want error", in, got)
		}
	}
}

func TestValidateAcmeEmail(t *testing.T) {
	if got, err := ValidateAcmeEmail(" admin@example.com "); err != nil || got != "admin@example.com" {
		t.Errorf("valid email = %q, %v", got, err)
	}
	for _, in := range []string{"", "not-an-email", "a@b", "Admin <admin@example.com>", "@example.com"} {
		if _, err := ValidateAcmeEmail(in); err == nil {
			t.Errorf("ValidateAcmeEmail(%q) want error", in)
		}
	}
}

func TestAcmeNeedsRenewalAndDaysLeft(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		notAfter time.Time
		renew    bool
		days     int
	}{
		{now.Add(90 * 24 * time.Hour), false, 90},
		{now.Add(31 * 24 * time.Hour), false, 31},
		{now.Add(30 * 24 * time.Hour), true, 30}, // boundary: inside window
		{now.Add(29*24*time.Hour + 12*time.Hour), true, 29},
		{now.Add(time.Hour), true, 0},
		{now.Add(-time.Hour), true, -1},
		{now.Add(-10 * 24 * time.Hour), true, -10},
	}
	for _, tc := range cases {
		if got := AcmeNeedsRenewal(tc.notAfter, now); got != tc.renew {
			t.Errorf("AcmeNeedsRenewal(%v) = %v, want %v", tc.notAfter, got, tc.renew)
		}
		if got := acmeDaysLeft(tc.notAfter, now); got != tc.days {
			t.Errorf("acmeDaysLeft(%v) = %d, want %d", tc.notAfter, got, tc.days)
		}
	}
}

func TestAcmeChallengeHandler(t *testing.T) {
	store := newAcmeChallengeStore()
	store.set("tok123", "tok123.thumbprint")
	srv := httptest.NewServer(store.handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/.well-known/acme-challenge/tok123")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "tok123.thumbprint" {
		t.Errorf("challenge = %d %q", resp.StatusCode, body)
	}
	for _, path := range []string{"/", "/.well-known/acme-challenge/", "/.well-known/acme-challenge/unknown",
		"/.well-known/acme-challenge/a/b", "/panel/"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
	resp, err = http.Post(srv.URL+"/.well-known/acme-challenge/tok123", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("POST challenge = %d, want 404", resp.StatusCode)
	}
	store.del("tok123")
	resp, err = http.Get(srv.URL + "/.well-known/acme-challenge/tok123")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("deleted token = %d, want 404", resp.StatusCode)
	}
}

// writeTestCert drops a self-signed cert for domain expiring at notAfter into
// dir using the service's file layout.
func writeTestCert(t *testing.T, svc *AcmeService, domain string, notAfter time.Time) {
	t.Helper()
	certFile, _, _ := svc.CertPaths(domain)
	if err := os.MkdirAll(filepath.Dir(certFile), 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain, Organization: []string{"Test CA"}},
		DNSNames:     []string{domain},
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certFile, pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAcmeSettingsAndStatus(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	svc := &AcmeService{certDir: t.TempDir(), now: func() time.Time { return now }}
	settings := &svc.settingService

	// Defaults on a fresh DB.
	st, err := svc.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.Domain != "" || st.HasCert || !st.NeedsRenewal {
		t.Errorf("fresh status = %+v", st)
	}

	// Round-trip every acme setting.
	if err := settings.SetAcmeEnable(true); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetAcmeDomain("panel.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetAcmeEmail("admin@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetAcmeStaging(true); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetAcmeLastIssued(now.Unix()); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetAcmeLastError("boom"); err != nil {
		t.Fatal(err)
	}
	st, err = svc.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Domain != "panel.example.com" || st.Email != "admin@example.com" ||
		!st.Staging || st.LastIssuedAt != now.Unix() || st.LastError != "boom" || st.HasCert {
		t.Errorf("configured status = %+v", st)
	}
	if want := filepath.Join(svc.certDir, "panel.example.com.crt"); st.CertFile != want {
		t.Errorf("CertFile = %q, want %q", st.CertFile, want)
	}

	// Expiry parse: 45 days left, no renewal needed.
	writeTestCert(t, svc, "panel.example.com", now.Add(45*24*time.Hour))
	st, err = svc.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !st.HasCert || st.DaysLeft != 45 || st.Expired || st.NeedsRenewal ||
		st.NotAfter == nil || !st.NotAfter.Equal(now.Add(45*24*time.Hour)) ||
		len(st.DNSNames) != 1 || st.DNSNames[0] != "panel.example.com" {
		t.Errorf("cert status = %+v", st)
	}

	// Inside the renewal window, then expired.
	writeTestCert(t, svc, "panel.example.com", now.Add(10*24*time.Hour))
	if st, _ = svc.Status(); !st.NeedsRenewal || st.DaysLeft != 10 || st.Expired {
		t.Errorf("renewal-window status = %+v", st)
	}
	writeTestCert(t, svc, "panel.example.com", now.Add(-24*time.Hour))
	if st, _ = svc.Status(); !st.NeedsRenewal || !st.Expired || st.DaysLeft != -1 {
		t.Errorf("expired status = %+v", st)
	}
}

func TestAcmeCheckAndRenewNoOps(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	svc := &AcmeService{certDir: t.TempDir(), now: func() time.Time { return now }}
	ctx := context.Background()

	// Disabled: no-op even with no cert.
	if renewed, err := svc.CheckAndRenew(ctx); renewed || err != nil {
		t.Errorf("disabled CheckAndRenew = %v, %v", renewed, err)
	}
	// Enabled but unconfigured: no-op.
	if err := svc.settingService.SetAcmeEnable(true); err != nil {
		t.Fatal(err)
	}
	if renewed, err := svc.CheckAndRenew(ctx); renewed || err != nil {
		t.Errorf("unconfigured CheckAndRenew = %v, %v", renewed, err)
	}
	// Enabled, configured, cert fresh: no-op.
	_ = svc.settingService.SetAcmeDomain("panel.example.com")
	_ = svc.settingService.SetAcmeEmail("admin@example.com")
	writeTestCert(t, svc, "panel.example.com", now.Add(60*24*time.Hour))
	if renewed, err := svc.CheckAndRenew(ctx); renewed || err != nil {
		t.Errorf("fresh-cert CheckAndRenew = %v, %v", renewed, err)
	}
	// Renew with nothing configured errors clearly.
	_ = svc.settingService.SetAcmeDomain("")
	_ = svc.settingService.SetAcmeEmail("")
	if _, err := svc.Renew(ctx); err == nil || !strings.Contains(err.Error(), "issue a certificate first") {
		t.Errorf("Renew unconfigured err = %v", err)
	}
}

func TestAcmeIssuePortOccupied(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	svc := &AcmeService{certDir: t.TempDir(), listenAddr: ln.Addr().String(),
		directoryURL: "http://127.0.0.1:1/directory"} // never reached: bind fails first
	_, err = svc.Issue(context.Background(), AcmeIssueRequest{
		Domain: "panel.example.com", Email: "admin@example.com", EnableAutoRenew: true,
	})
	if err == nil || !strings.Contains(err.Error(), "port 80 is probably already in use") {
		t.Fatalf("occupied-port err = %v", err)
	}
	// Failure is recorded for the status endpoint; config is not half-saved.
	st, serr := svc.Status()
	if serr != nil {
		t.Fatal(serr)
	}
	if st.LastError == "" || st.Domain != "" || st.Enabled {
		t.Errorf("status after failed issue = %+v", st)
	}
}

// fakeACME is a minimal RFC 8555 server: it ignores JWS signatures, serves
// the directory/account/order/authz/finalize/cert endpoints, performs the
// real HTTP-01 fetch against the service's challenge listener, and signs the
// CSR with a test CA. It proves the full issuance flow with zero Let's
// Encrypt traffic.
type fakeACME struct {
	t           *testing.T
	srv         *httptest.Server
	challengeAt string // host:port of the service challenge listener
	domain      string
	token       string

	mu         sync.Mutex
	authzValid bool
	certPEM    []byte
	fetched    string // challenge response body the fake CA observed
	nonceSeq   int
}

func newFakeACME(t *testing.T, challengeAt, domain string) *fakeACME {
	t.Helper()
	f := &fakeACME{t: t, challengeAt: challengeAt, domain: domain, token: "test-token_123"}
	mux := http.NewServeMux()
	mux.HandleFunc("/directory", f.directory)
	mux.HandleFunc("/new-nonce", f.nonceOnly)
	mux.HandleFunc("/new-account", f.newAccount)
	mux.HandleFunc("/new-order", f.newOrder)
	mux.HandleFunc("/order/1", f.getOrder)
	mux.HandleFunc("/authz/1", f.getAuthz)
	mux.HandleFunc("/challenge/1", f.acceptChallenge)
	mux.HandleFunc("/finalize/1", f.finalize)
	mux.HandleFunc("/cert/1", f.getCert)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeACME) url(path string) string { return f.srv.URL + path }

func (f *fakeACME) writeJSON(w http.ResponseWriter, status int, v any) {
	f.mu.Lock()
	f.nonceSeq++
	nonce := fmt.Sprintf("nonce-%d", f.nonceSeq)
	f.mu.Unlock()
	w.Header().Set("Replay-Nonce", nonce)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeACME) directory(w http.ResponseWriter, r *http.Request) {
	f.writeJSON(w, http.StatusOK, map[string]any{
		"newNonce":   f.url("/new-nonce"),
		"newAccount": f.url("/new-account"),
		"newOrder":   f.url("/new-order"),
		"revokeCert": f.url("/revoke"),
		"keyChange":  f.url("/key-change"),
		"meta":       map[string]any{"termsOfService": f.url("/tos")},
	})
}

func (f *fakeACME) nonceOnly(w http.ResponseWriter, r *http.Request) {
	f.writeJSON(w, http.StatusOK, map[string]any{})
}

func (f *fakeACME) newAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Location", f.url("/account/1"))
	f.writeJSON(w, http.StatusCreated, map[string]any{
		"status": "valid", "contact": []string{"mailto:admin@example.com"},
	})
}

func (f *fakeACME) orderJSON(status string) map[string]any {
	return map[string]any{
		"status":         status,
		"expires":        time.Now().Add(time.Hour).Format(time.RFC3339),
		"identifiers":    []map[string]string{{"type": "dns", "value": f.domain}},
		"authorizations": []string{f.url("/authz/1")},
		"finalize":       f.url("/finalize/1"),
		"certificate":    f.url("/cert/1"),
	}
}

func (f *fakeACME) newOrder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Location", f.url("/order/1"))
	f.writeJSON(w, http.StatusCreated, f.orderJSON("pending"))
}

func (f *fakeACME) getOrder(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	valid, issued := f.authzValid, f.certPEM != nil
	f.mu.Unlock()
	status := "pending"
	if issued {
		status = "valid"
	} else if valid {
		status = "ready"
	}
	w.Header().Set("Location", f.url("/order/1"))
	f.writeJSON(w, http.StatusOK, f.orderJSON(status))
}

func (f *fakeACME) getAuthz(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	valid := f.authzValid
	f.mu.Unlock()
	status := "pending"
	if valid {
		status = "valid"
	}
	f.writeJSON(w, http.StatusOK, map[string]any{
		"status":     status,
		"identifier": map[string]string{"type": "dns", "value": f.domain},
		"expires":    time.Now().Add(time.Hour).Format(time.RFC3339),
		"challenges": []map[string]any{
			{"type": "dns-01", "url": f.url("/challenge/dns"), "token": "dns-token", "status": "pending"},
			{"type": "http-01", "url": f.url("/challenge/1"), "token": f.token, "status": status},
		},
	})
}

// acceptChallenge performs the HTTP-01 fetch exactly like a CA would, then
// marks the authorization valid.
func (f *fakeACME) acceptChallenge(w http.ResponseWriter, r *http.Request) {
	resp, err := http.Get("http://" + f.challengeAt + "/.well-known/acme-challenge/" + f.token)
	if err != nil {
		f.t.Errorf("fake CA challenge fetch: %v", err)
		http.Error(w, "fetch failed", http.StatusInternalServerError)
		return
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	f.mu.Lock()
	f.fetched = string(body)
	f.authzValid = resp.StatusCode == http.StatusOK && strings.HasPrefix(string(body), f.token+".")
	f.mu.Unlock()
	f.writeJSON(w, http.StatusOK, map[string]any{
		"type": "http-01", "url": f.url("/challenge/1"), "token": f.token, "status": "processing",
	})
}

// jwsPayload extracts the payload of a JWS POST body (signature ignored).
func jwsPayload(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var jws struct {
		Payload string `json:"payload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&jws); err != nil {
		t.Fatalf("decode JWS: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(jws.Payload)
	if err != nil {
		t.Fatalf("decode JWS payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal JWS payload: %v", err)
	}
	return payload
}

func (f *fakeACME) finalize(w http.ResponseWriter, r *http.Request) {
	payload := jwsPayload(f.t, r)
	csrB64, _ := payload["csr"].(string)
	csrDER, err := base64.RawURLEncoding.DecodeString(csrB64)
	if err != nil {
		f.t.Fatalf("decode CSR: %v", err)
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		f.t.Fatalf("parse CSR: %v", err)
	}
	if err := csr.CheckSignature(); err != nil {
		f.t.Fatalf("CSR signature: %v", err)
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "Fake Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		f.t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(101),
		Subject:      csr.Subject,
		DNSNames:     csr.DNSNames,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(90 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caTmpl, csr.PublicKey, caKey)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.certPEM = append(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})...,
	)
	f.mu.Unlock()
	w.Header().Set("Location", f.url("/order/1"))
	f.writeJSON(w, http.StatusOK, f.orderJSON("valid"))
}

func (f *fakeACME) getCert(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Replay-Nonce", "nonce-cert")
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	_, _ = w.Write(f.certPEM)
}

func TestAcmeIssueAgainstFakeCA(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))

	// Reserve a free port for the challenge listener, then release it for
	// the service to bind.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	challengeAddr := probe.Addr().String()
	probe.Close()

	fake := newFakeACME(t, challengeAddr, "panel.example.com")
	svc := &AcmeService{
		certDir:      t.TempDir(),
		listenAddr:   challengeAddr,
		directoryURL: fake.url("/directory"),
	}
	result, err := svc.Issue(context.Background(), AcmeIssueRequest{
		Domain: "Panel.Example.com", Email: "admin@example.com",
		Staging: true, EnableAutoRenew: true,
	})
	if err != nil {
		t.Fatalf("Issue against fake CA: %v", err)
	}
	if !result.RestartRequired {
		t.Error("RestartRequired = false, want true")
	}
	st := result.Status
	if !st.HasCert || !st.Enabled || !st.Staging || st.Domain != "panel.example.com" ||
		st.DaysLeft < 89 || st.DaysLeft > 90 || st.NeedsRenewal || st.LastIssuedAt == 0 || st.LastError != "" {
		t.Errorf("status after issue = %+v", st)
	}
	if fake.fetched == "" || !strings.HasPrefix(fake.fetched, fake.token+".") {
		t.Errorf("fake CA observed challenge response %q", fake.fetched)
	}

	// Files on disk: loadable key pair, tight key permissions, account key.
	certFile, keyFile, accountKeyFile := svc.CertPaths("panel.example.com")
	if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
		t.Errorf("issued key pair does not load: %v", err)
	}
	for _, path := range []string{keyFile, accountKeyFile} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %o, want 600", path, info.Mode().Perm())
		}
	}
	// Web + sub settings point at the issued files.
	if got, _ := svc.settingService.GetCertFile(); got != certFile {
		t.Errorf("webCertFile = %q, want %q", got, certFile)
	}
	if got, _ := svc.settingService.GetKeyFile(); got != keyFile {
		t.Errorf("webKeyFile = %q, want %q", got, keyFile)
	}
	if got, _ := svc.settingService.GetSubCertFile(); got != certFile {
		t.Errorf("subCertFile = %q, want %q", got, certFile)
	}
	if got, _ := svc.settingService.GetSubKeyFile(); got != keyFile {
		t.Errorf("subKeyFile = %q, want %q", got, keyFile)
	}

	// Challenge listener is gone after issuance.
	if ln, err := net.Listen("tcp", challengeAddr); err != nil {
		t.Errorf("challenge port still bound after issue: %v", err)
	} else {
		ln.Close()
	}

	// Renew-now reuses stored config and keeps the toggle.
	if _, err := svc.Renew(context.Background()); err != nil {
		t.Fatalf("Renew against fake CA: %v", err)
	}
	if enabled, _ := svc.settingService.GetAcmeEnable(); !enabled {
		t.Error("auto-renew toggle lost after renew")
	}
	// Fresh cert: daily check is a no-op.
	if renewed, err := svc.CheckAndRenew(context.Background()); renewed || err != nil {
		t.Errorf("CheckAndRenew after renew = %v, %v", renewed, err)
	}
}
