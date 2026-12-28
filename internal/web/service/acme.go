package service

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Let's Encrypt issuance from the panel (item 7).
//
// The flow is RFC 8555 via golang.org/x/crypto/acme (already a module
// dependency through x/crypto; no new external deps) with the HTTP-01
// challenge only:
//
//   - A temporary plain-HTTP listener is opened on :80 for the duration of
//     the issuance and serves only /.well-known/acme-challenge/<token>.
//     The panel itself normally listens on its own port (2053) and does not
//     own :80, so issuance fails fast with a clear error when :80 is taken
//     (another web server, a reverse proxy, ...) or cannot be bound
//     (non-root process on Linux). Nothing else is served on that listener.
//   - The domain's DNS A/AAAA record must point at this host and port 80
//     must be reachable from the internet for validation to succeed.
//   - Wildcard domains are not supported (they require DNS-01).
//
// Issued material lives under <DB folder>/certs/:
//
//	<domain>.crt        full chain PEM (0644)
//	<domain>.key        private key PEM (0600, fresh ECDSA P-256 per issuance)
//	acme-account.key    ACME account key PEM (0600, created once, reused)
//
// On success webCertFile/webKeyFile and subCertFile/subKeyFile are pointed at
// the new files. The web and subscription servers load their key pair once at
// startup, so a panel restart is required before the new certificate is
// served; every issuance result reports RestartRequired=true.
//
// Auto-renewal is driven by job.AcmeRenewJob (daily): when acmeEnable is on
// and the stored certificate is missing or expires within
// AcmeRenewBeforeDays, it re-issues for the stored domain/email. Renewal
// also needs :80 free at that moment and likewise needs a panel restart to
// take effect, which the job logs loudly.

const (
	// AcmeStagingDirectoryURL is the Let's Encrypt staging directory:
	// untrusted certificates but far higher rate limits, for testing.
	AcmeStagingDirectoryURL = "https://acme-staging-v02.api.letsencrypt.org/directory"

	// AcmeRenewBeforeDays is the renewal window: a certificate expiring in
	// this many days or fewer is renewed by the daily job.
	AcmeRenewBeforeDays = 30

	acmeChallengePathPrefix = "/.well-known/acme-challenge/"
	acmeAccountKeyFile      = "acme-account.key"
	acmeDefaultListenAddr   = ":80"
)

// acmeIssueMu serializes issuance across every AcmeService instance (HTTP
// handlers and the renewal job construct separate values). A second caller
// fails immediately instead of queueing behind a minutes-long issuance.
var acmeIssueMu sync.Mutex

// ErrAcmeInProgress is returned when an issuance/renewal is already running.
var ErrAcmeInProgress = errors.New("a certificate issuance is already in progress")

// AcmeService issues and renews Let's Encrypt certificates for the panel and
// subscription servers. The zero value is usable; the unexported fields are
// test seams (temp cert dir, fake directory URL, unprivileged listen port).
type AcmeService struct {
	settingService SettingService

	certDir      string       // empty: <DB folder>/certs
	directoryURL string       // empty: production or staging per settings/request
	listenAddr   string       // empty: ":80"
	httpClient   *http.Client // nil: acme package default
	now          func() time.Time
}

// AcmeStatus is the UI-facing snapshot returned by GET /panel/api/acme/status
// and embedded in issue/renew results.
type AcmeStatus struct {
	Enabled      bool       `json:"enabled"` // auto-renew toggle
	Domain       string     `json:"domain"`
	Email        string     `json:"email"`
	Staging      bool       `json:"staging"`
	CertFile     string     `json:"certFile"` // where the ACME cert for Domain lives
	KeyFile      string     `json:"keyFile"`
	HasCert      bool       `json:"hasCert"`
	Issuer       string     `json:"issuer,omitempty"`
	DNSNames     []string   `json:"dnsNames,omitempty"`
	NotBefore    *time.Time `json:"notBefore,omitempty"`
	NotAfter     *time.Time `json:"notAfter,omitempty"`
	DaysLeft     int        `json:"daysLeft"` // floor days until expiry; negative once expired
	Expired      bool       `json:"expired"`
	NeedsRenewal bool       `json:"needsRenewal"` // missing, expired, or inside the renewal window
	WebCertFile  string     `json:"webCertFile"`  // current webCertFile setting
	SubCertFile  string     `json:"subCertFile"`  // current subCertFile setting
	LastIssuedAt int64      `json:"lastIssuedAt"` // unix seconds, 0 = never
	LastError    string     `json:"lastError,omitempty"`
}

// AcmeIssueRequest is the body of POST /panel/api/acme/issue.
type AcmeIssueRequest struct {
	Domain          string `json:"domain"`
	Email           string `json:"email"`
	Staging         bool   `json:"staging"`
	EnableAutoRenew bool   `json:"enableAutoRenew"`
}

// AcmeIssueResult is returned by a successful issue/renew.
type AcmeIssueResult struct {
	Status          *AcmeStatus `json:"status"`
	RestartRequired bool        `json:"restartRequired"`
	Message         string      `json:"message"`
}

func (s *AcmeService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *AcmeService) certDirPath() string {
	if s.certDir != "" {
		return s.certDir
	}
	return filepath.Join(config.GetDBFolderPath(), "certs")
}

// CertPaths returns where the certificate, key and account key for domain
// are (or will be) stored.
func (s *AcmeService) CertPaths(domain string) (certFile, keyFile, accountKeyFile string) {
	dir := s.certDirPath()
	return filepath.Join(dir, domain+".crt"),
		filepath.Join(dir, domain+".key"),
		filepath.Join(dir, acmeAccountKeyFile)
}

func (s *AcmeService) directory(staging bool) string {
	if s.directoryURL != "" {
		return s.directoryURL
	}
	if staging {
		return AcmeStagingDirectoryURL
	}
	return acme.LetsEncryptURL
}

var acmeDomainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizeAcmeDomain validates and canonicalizes a domain for HTTP-01
// issuance. Schemes, ports, paths, wildcards and bare IPs are rejected with
// an explanation the UI can show verbatim.
func NormalizeAcmeDomain(raw string) (string, error) {
	domain := strings.ToLower(strings.TrimSpace(raw))
	domain = strings.TrimSuffix(domain, ".")
	if domain == "" {
		return "", errors.New("domain is required")
	}
	if strings.Contains(domain, "://") || strings.ContainsAny(domain, "/:?#@ \t") {
		return "", fmt.Errorf("enter a bare domain like panel.example.com, without scheme, port or path: %q", raw)
	}
	if strings.HasPrefix(domain, "*.") {
		return "", errors.New("wildcard domains need the DNS-01 challenge, which is not supported; enter a concrete host name")
	}
	if ip := net.ParseIP(domain); ip != nil {
		return "", errors.New("Let's Encrypt HTTP-01 needs a domain name, not an IP address")
	}
	if len(domain) > 253 {
		return "", errors.New("domain is too long")
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%q is not a fully qualified domain name", domain)
	}
	for _, label := range labels {
		if !acmeDomainLabel.MatchString(label) {
			return "", fmt.Errorf("invalid domain label %q in %q", label, domain)
		}
	}
	return domain, nil
}

// ValidateAcmeEmail checks the contact address registered with the account.
func ValidateAcmeEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	if email == "" {
		return "", errors.New("email is required (Let's Encrypt sends expiry notices there)")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", fmt.Errorf("invalid email address: %q", raw)
	}
	at := strings.LastIndex(email, "@")
	if at < 0 || !strings.Contains(email[at+1:], ".") {
		return "", fmt.Errorf("invalid email address: %q", raw)
	}
	return email, nil
}

// AcmeNeedsRenewal reports whether a certificate expiring at notAfter is
// inside the renewal window at time now (expiry in <= AcmeRenewBeforeDays).
func AcmeNeedsRenewal(notAfter, now time.Time) bool {
	return !notAfter.After(now.Add(AcmeRenewBeforeDays * 24 * time.Hour))
}

// acmeDaysLeft is whole days until expiry, floored, negative once expired.
func acmeDaysLeft(notAfter, now time.Time) int {
	return int(math.Floor(notAfter.Sub(now).Hours() / 24))
}

// parseAcmeCertFile reads the leaf certificate from a PEM file.
func parseAcmeCertFile(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("no CERTIFICATE block in %s", path)
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		return x509.ParseCertificate(block.Bytes)
	}
}

// Status snapshots the stored ACME configuration plus the on-disk
// certificate's expiry. A missing/unreadable cert is reported via
// HasCert=false + NeedsRenewal=true, not as an error, so the UI can render
// the "no certificate yet" state.
func (s *AcmeService) Status() (*AcmeStatus, error) {
	st := &AcmeStatus{}
	var err error
	if st.Enabled, err = s.settingService.GetAcmeEnable(); err != nil {
		return nil, err
	}
	if st.Domain, err = s.settingService.GetAcmeDomain(); err != nil {
		return nil, err
	}
	if st.Email, err = s.settingService.GetAcmeEmail(); err != nil {
		return nil, err
	}
	if st.Staging, err = s.settingService.GetAcmeStaging(); err != nil {
		return nil, err
	}
	if st.LastIssuedAt, err = s.settingService.GetAcmeLastIssued(); err != nil {
		return nil, err
	}
	if st.LastError, err = s.settingService.GetAcmeLastError(); err != nil {
		return nil, err
	}
	st.WebCertFile, _ = s.settingService.GetCertFile()
	st.SubCertFile, _ = s.settingService.GetSubCertFile()
	st.NeedsRenewal = true
	if st.Domain == "" {
		return st, nil
	}
	st.CertFile, st.KeyFile, _ = s.CertPaths(st.Domain)
	cert, err := parseAcmeCertFile(st.CertFile)
	if err != nil {
		return st, nil
	}
	now := s.clock()
	st.HasCert = true
	st.Issuer = cert.Issuer.CommonName
	if st.Issuer == "" {
		st.Issuer = cert.Issuer.String()
	}
	st.DNSNames = cert.DNSNames
	notBefore, notAfter := cert.NotBefore, cert.NotAfter
	st.NotBefore = &notBefore
	st.NotAfter = &notAfter
	st.DaysLeft = acmeDaysLeft(notAfter, now)
	st.Expired = !now.Before(notAfter)
	st.NeedsRenewal = AcmeNeedsRenewal(notAfter, now)
	return st, nil
}

// Issue obtains a fresh certificate for req.Domain and, on success, stores
// the configuration (domain/email/staging/auto-renew toggle) and points the
// web + subscription cert settings at the new files. The caller must tell
// the operator a panel restart is required (result.RestartRequired).
func (s *AcmeService) Issue(ctx context.Context, req AcmeIssueRequest) (*AcmeIssueResult, error) {
	domain, err := NormalizeAcmeDomain(req.Domain)
	if err != nil {
		return nil, err
	}
	email, err := ValidateAcmeEmail(req.Email)
	if err != nil {
		return nil, err
	}
	return s.issue(ctx, domain, email, req.Staging, &req.EnableAutoRenew)
}

// Renew re-issues for the stored domain/email/staging, keeping the current
// auto-renew toggle. It is the "renew now" endpoint and the daily job's
// workhorse; it does not check the expiry window.
func (s *AcmeService) Renew(ctx context.Context) (*AcmeIssueResult, error) {
	domain, err := s.settingService.GetAcmeDomain()
	if err != nil {
		return nil, err
	}
	email, err := s.settingService.GetAcmeEmail()
	if err != nil {
		return nil, err
	}
	staging, err := s.settingService.GetAcmeStaging()
	if err != nil {
		return nil, err
	}
	if domain == "" || email == "" {
		return nil, errors.New("no ACME domain/email configured yet; issue a certificate first")
	}
	return s.issue(ctx, domain, email, staging, nil)
}

// CheckAndRenew is the daily auto-renew decision: no-op unless auto-renew is
// enabled and the certificate is missing or inside the renewal window.
// renewed reports whether a new certificate was actually issued (the caller
// logs that a panel restart is needed to serve it).
func (s *AcmeService) CheckAndRenew(ctx context.Context) (renewed bool, err error) {
	enabled, err := s.settingService.GetAcmeEnable()
	if err != nil || !enabled {
		return false, err
	}
	st, err := s.Status()
	if err != nil {
		return false, err
	}
	if st.Domain == "" || st.Email == "" {
		logger.Warning("acme: auto-renew is enabled but no domain/email is configured; skipping")
		return false, nil
	}
	if !st.NeedsRenewal {
		return false, nil
	}
	if _, err := s.Renew(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// issue runs one full HTTP-01 issuance. enableAutoRenew, when non-nil, is
// stored as the toggle; nil preserves the stored toggle (renewals).
func (s *AcmeService) issue(ctx context.Context, domain, email string, staging bool, enableAutoRenew *bool) (*AcmeIssueResult, error) {
	if !acmeIssueMu.TryLock() {
		return nil, ErrAcmeInProgress
	}
	defer acmeIssueMu.Unlock()

	result, err := s.issueLocked(ctx, domain, email, staging, enableAutoRenew)
	if err != nil {
		// Best effort: surface the failure in status for the UI/job log.
		_ = s.settingService.SetAcmeLastError(err.Error())
		return nil, err
	}
	return result, nil
}

func (s *AcmeService) issueLocked(ctx context.Context, domain, email string, staging bool, enableAutoRenew *bool) (*AcmeIssueResult, error) {
	certFile, keyFile, accountKeyFile := s.CertPaths(domain)
	if err := os.MkdirAll(filepath.Dir(certFile), 0o700); err != nil {
		return nil, fmt.Errorf("create certificate directory: %w", err)
	}
	accountKey, err := loadOrCreateAcmeAccountKey(accountKeyFile)
	if err != nil {
		return nil, err
	}

	// Open the challenge listener before talking to the CA: if :80 is taken
	// we fail in milliseconds, without burning an order against the
	// Let's Encrypt rate limits.
	challenges := newAcmeChallengeStore()
	listenAddr := s.listenAddr
	if listenAddr == "" {
		listenAddr = acmeDefaultListenAddr
	}
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, acmeListenError(listenAddr, err)
	}
	challengeServer := &http.Server{
		Handler:           challenges.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = challengeServer.Serve(listener) }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = challengeServer.Shutdown(shutdownCtx)
	}()

	client := &acme.Client{
		Key:          accountKey,
		DirectoryURL: s.directory(staging),
		HTTPClient:   s.httpClient,
		UserAgent:    "parham-3x-ui",
	}
	_, err = client.Register(ctx, &acme.Account{Contact: []string{"mailto:" + email}}, acme.AcceptTOS)
	if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, fmt.Errorf("register ACME account: %w", err)
	}

	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(domain))
	if err != nil {
		return nil, fmt.Errorf("create ACME order for %s: %w", domain, err)
	}
	for _, authzURL := range order.AuthzURLs {
		if err := s.fulfillHTTP01(ctx, client, challenges, authzURL); err != nil {
			return nil, err
		}
	}
	order, err = client.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, fmt.Errorf("wait for ACME order: %w", err)
	}
	if order.Status != acme.StatusReady && order.Status != acme.StatusValid {
		return nil, fmt.Errorf("ACME order for %s ended in status %q", domain, order.Status)
	}

	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate certificate key: %w", err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: domain},
		DNSNames: []string{domain},
	}, certKey)
	if err != nil {
		return nil, fmt.Errorf("create CSR: %w", err)
	}
	chainDER, _, err := client.CreateCertFromOrder(ctx, order, csrDER, true)
	if err != nil {
		return nil, fmt.Errorf("finalize ACME order for %s: %w", domain, err)
	}
	if len(chainDER) == 0 {
		return nil, errors.New("ACME server returned an empty certificate chain")
	}
	// Sanity-check the leaf before it replaces anything on disk.
	leaf, err := x509.ParseCertificate(chainDER[0])
	if err != nil {
		return nil, fmt.Errorf("parse issued certificate: %w", err)
	}
	if err := leaf.VerifyHostname(domain); err != nil {
		return nil, fmt.Errorf("issued certificate does not cover %s: %w", domain, err)
	}

	var certPEM []byte
	for _, der := range chainDER {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(certKey)
	if err != nil {
		return nil, fmt.Errorf("marshal certificate key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	// Key first, then cert: a crash between the two leaves the old cert with
	// a mismatched key only until the next issuance, never a new cert whose
	// key is missing. Both writes are atomic renames.
	if err := writeFileAtomic(keyFile, keyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("write certificate key: %w", err)
	}
	if err := writeFileAtomic(certFile, certPEM, 0o644); err != nil {
		return nil, fmt.Errorf("write certificate: %w", err)
	}

	// Persist configuration + point web/sub at the new files.
	setters := []func() error{
		func() error { return s.settingService.SetAcmeDomain(domain) },
		func() error { return s.settingService.SetAcmeEmail(email) },
		func() error { return s.settingService.SetAcmeStaging(staging) },
		func() error { return s.settingService.SetCertFile(certFile) },
		func() error { return s.settingService.SetKeyFile(keyFile) },
		func() error { return s.settingService.SetSubCertFile(certFile) },
		func() error { return s.settingService.SetSubKeyFile(keyFile) },
		func() error { return s.settingService.SetAcmeLastIssued(s.clock().Unix()) },
		func() error { return s.settingService.SetAcmeLastError("") },
	}
	if enableAutoRenew != nil {
		setters = append(setters, func() error { return s.settingService.SetAcmeEnable(*enableAutoRenew) })
	}
	for _, set := range setters {
		if err := set(); err != nil {
			return nil, fmt.Errorf("certificate issued to %s but saving settings failed: %w", certFile, err)
		}
	}
	logger.Infof("acme: issued certificate for %s (expires %s), stored at %s; panel restart required to serve it",
		domain, leaf.NotAfter.Format(time.RFC3339), certFile)

	st, err := s.Status()
	if err != nil {
		return nil, err
	}
	return &AcmeIssueResult{
		Status:          st,
		RestartRequired: true,
		Message:         "certificate issued; restart the panel to start serving it",
	}, nil
}

// fulfillHTTP01 answers one authorization's http-01 challenge through the
// temporary :80 listener and waits for the CA to validate it.
func (s *AcmeService) fulfillHTTP01(ctx context.Context, client *acme.Client, challenges *acmeChallengeStore, authzURL string) error {
	authz, err := client.GetAuthorization(ctx, authzURL)
	if err != nil {
		return fmt.Errorf("fetch ACME authorization: %w", err)
	}
	if authz.Status == acme.StatusValid {
		return nil // still-valid authorization from a previous order
	}
	var challenge *acme.Challenge
	for _, c := range authz.Challenges {
		if c.Type == "http-01" {
			challenge = c
			break
		}
	}
	if challenge == nil {
		return fmt.Errorf("ACME server offered no http-01 challenge for %s", authz.Identifier.Value)
	}
	response, err := client.HTTP01ChallengeResponse(challenge.Token)
	if err != nil {
		return fmt.Errorf("compute http-01 response: %w", err)
	}
	challenges.set(challenge.Token, response)
	defer challenges.del(challenge.Token)
	if _, err := client.Accept(ctx, challenge); err != nil {
		return fmt.Errorf("accept http-01 challenge: %w", err)
	}
	if _, err := client.WaitAuthorization(ctx, authzURL); err != nil {
		return fmt.Errorf("http-01 validation for %s failed (is DNS pointing at this host and port 80 reachable from the internet?): %w",
			authz.Identifier.Value, err)
	}
	return nil
}

// acmeListenError turns a bind failure into operator-actionable text.
func acmeListenError(addr string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("cannot bind %s: permission denied (binding port 80 needs root or CAP_NET_BIND_SERVICE); run the panel as root or free the port via a reverse proxy: %w", addr, err)
	}
	return fmt.Errorf("cannot bind %s for the HTTP-01 challenge: port 80 is probably already in use by another service (web server/reverse proxy); stop it or free port 80, then retry: %w", addr, err)
}

// loadOrCreateAcmeAccountKey reuses the stored account key so renewals keep
// the same ACME account (and its rate-limit history).
func loadOrCreateAcmeAccountKey(path string) (crypto.Signer, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("account key file %s is not PEM; delete it to register a new account", path)
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			// Tolerate a SEC1 EC key written by hand.
			if ecKey, ecErr := x509.ParseECPrivateKey(block.Bytes); ecErr == nil {
				return ecKey, nil
			}
			return nil, fmt.Errorf("parse account key %s: %w", path, err)
		}
		signer, ok := parsed.(crypto.Signer)
		if !ok {
			return nil, fmt.Errorf("account key %s is not a signing key", path)
		}
		return signer, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read account key: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate account key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal account key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := writeFileAtomic(path, pemBytes, 0o600); err != nil {
		return nil, fmt.Errorf("write account key: %w", err)
	}
	return key, nil
}

// writeFileAtomic writes via a same-directory temp file + rename so a crash
// never leaves a truncated cert/key behind.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".acme-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// acmeChallengeStore holds the token -> key-authorization answers the
// temporary :80 listener serves during issuance. Everything outside
// /.well-known/acme-challenge/<known token> is a 404.
type acmeChallengeStore struct {
	mu        sync.RWMutex
	responses map[string]string
}

func newAcmeChallengeStore() *acmeChallengeStore {
	return &acmeChallengeStore{responses: make(map[string]string)}
}

func (s *acmeChallengeStore) set(token, response string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responses[token] = response
}

func (s *acmeChallengeStore) del(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.responses, token)
}

func (s *acmeChallengeStore) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		token, ok := strings.CutPrefix(r.URL.Path, acmeChallengePathPrefix)
		if !ok || token == "" || strings.Contains(token, "/") {
			http.NotFound(w, r)
			return
		}
		s.mu.RLock()
		response, ok := s.responses[token]
		s.mu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(response))
	})
}
