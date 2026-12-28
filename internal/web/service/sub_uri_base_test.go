package service

import "testing"

// BuildSubURIBase is the single source of truth for the scheme://host[:port]
// prefix shown both on the panel's Client Information page and on the
// subscription page. The cases pin scheme selection (sub TLS cert/key),
// Sub Domain preference, standard-port omission, and IPv6 bracketing.
func TestBuildSubURIBase(t *testing.T) {
	setupConflictDB(t)
	t.Setenv("XUI_SUB_PUBLIC_HTTPS", "false")
	s := &SettingService{}

	set := func(subDomain, port, cert, key string) {
		if err := s.saveSetting("subDomain", subDomain); err != nil {
			t.Fatalf("set subDomain: %v", err)
		}
		if err := s.saveSetting("subPort", port); err != nil {
			t.Fatalf("set subPort: %v", err)
		}
		if err := s.saveSetting("subCertFile", cert); err != nil {
			t.Fatalf("set subCertFile: %v", err)
		}
		if err := s.saveSetting("subKeyFile", key); err != nil {
			t.Fatalf("set subKeyFile: %v", err)
		}
	}

	cases := []struct {
		name            string
		subDomain, port string
		cert, key       string
		host            string
		want            string
	}{
		{"no domain, plain, non-standard port", "", "2096", "", "", "panel.example.com", "http://panel.example.com:2096"},
		{"host carries a port — stripped, sub port applied", "", "2096", "", "", "panel.example.com:9999", "http://panel.example.com:2096"},
		{"sub domain preferred over host", "sub.cdn.com", "2096", "", "", "panel.example.com", "http://sub.cdn.com:2096"},
		{"tls + 443 omits the port", "sub.cdn.com", "443", "/c.crt", "/k.key", "panel.example.com", "https://sub.cdn.com"},
		{"plain + 80 omits the port", "", "80", "", "", "x.com", "http://x.com"},
		{"tls on a non-standard port keeps it", "", "2096", "/c.crt", "/k.key", "x.com", "https://x.com:2096"},
		{"ipv6 host is bracketed", "", "2096", "", "", "::1", "http://[::1]:2096"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			set(c.subDomain, c.port, c.cert, c.key)
			if got := s.BuildSubURIBase(c.host); got != c.want {
				t.Fatalf("BuildSubURIBase(%q) = %q, want %q", c.host, got, c.want)
			}
		})
	}

	t.Run("public HTTPS proxy omits internal port", func(t *testing.T) {
		t.Setenv("XUI_SUB_PUBLIC_HTTPS", "true")
		set("subs.example.com", "2096", "", "")
		if got := s.BuildSubURIBase("panel.example.com:2053"); got != "https://subs.example.com" {
			t.Fatalf("BuildSubURIBase() = %q, want %q", got, "https://subs.example.com")
		}
	})

	// The Docker image sets XUI_SUB_PUBLIC_HTTPS=true unconditionally, so a
	// raw-IP server must not inherit the platform-proxy form: nothing
	// listens on https://<IP> (443) there, while http://<IP>:2096 serves.
	publicHTTPSCases := []struct {
		name            string
		subDomain, port string
		cert, key       string
		host            string
		want            string
	}{
		{"raw IPv4 host, no sub domain", "", "2096", "", "", "23.109.214.191:25033", "http://23.109.214.191:2096"},
		{"raw IPv4 host without port", "", "2096", "", "", "23.109.214.191", "http://23.109.214.191:2096"},
		{"sub domain configured as IPv4", "23.109.214.191", "2096", "", "", "panel.example.com", "http://23.109.214.191:2096"},
		{"IPv6 host is bracketed with sub port", "", "2096", "", "", "[2001:db8::1]:2053", "http://[2001:db8::1]:2096"},
		{"sub domain configured as bare IPv6", "2001:db8::1", "2096", "", "", "panel.example.com", "http://[2001:db8::1]:2096"},
		{"localhost host", "", "2096", "", "", "localhost:2053", "http://localhost:2096"},
		{"single-label hostname", "", "2096", "", "", "myserver:2053", "http://myserver:2096"},
		{"platform domain host, no sub domain", "", "2096", "", "", "myapp.up.railway.app", "https://myapp.up.railway.app"},
		{"configured domain wins over IP host", "subs.example.com", "2096", "", "", "23.109.214.191:25033", "https://subs.example.com"},
		{"configured domain with explicit port", "subs.example.com:8443", "2096", "", "", "panel.example.com", "https://subs.example.com:8443"},
		{"configured IP with explicit port, plain", "23.109.214.191:8443", "2096", "", "", "panel.example.com", "http://23.109.214.191:8443"},
		{"IP host with sub TLS cert keeps https and port", "", "2096", "/c.crt", "/k.key", "23.109.214.191", "https://23.109.214.191:2096"},
		{"IP host, plain, port 80 omits port", "", "80", "", "", "23.109.214.191", "http://23.109.214.191"},
	}
	for _, c := range publicHTTPSCases {
		t.Run("public HTTPS: "+c.name, func(t *testing.T) {
			t.Setenv("XUI_SUB_PUBLIC_HTTPS", "true")
			set(c.subDomain, c.port, c.cert, c.key)
			if got := s.BuildSubURIBase(c.host); got != c.want {
				t.Fatalf("BuildSubURIBase(%q) = %q, want %q", c.host, got, c.want)
			}
		})
	}
}
