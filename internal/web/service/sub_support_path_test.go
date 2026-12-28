package service

import (
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/web/entity"
)

func TestNormalizeSubSupportURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		// Bare Telegram usernames become t.me links (Support-Url header).
		{"par1234mehr", "https://t.me/par1234mehr"},
		{"@par1234mehr", "https://t.me/par1234mehr"},
		{"  @par1234mehr  ", "https://t.me/par1234mehr"},
		{"tg://resolve?domain=par1234mehr", "https://t.me/par1234mehr"},
		// Already-URL forms keep working.
		{"t.me/par1234mehr", "https://t.me/par1234mehr"},
		{"https://t.me/par1234mehr", "https://t.me/par1234mehr"},
		{"https://support.example.com/help", "https://support.example.com/help"},
		{"support.example.com/help", "https://support.example.com/help"},
		{"mailto:help@example.com", "mailto:help@example.com"},
		// Placeholder templates are scheme-defaulted, never username-rewritten.
		{"https://support.example/?email={{EMAIL}}", "https://support.example/?email={{EMAIL}}"},
		{"support.example/?email={{EMAIL}}", "https://support.example/?email={{EMAIL}}"},
		// Too short / invalid usernames are not turned into t.me links.
		{"@ab", "https://@ab"},
	}
	for _, c := range cases {
		if got := NormalizeSubSupportURL(c.in); got != c.want {
			t.Errorf("NormalizeSubSupportURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestGetSubSupportUrlNormalizesStoredUsername(t *testing.T) {
	setupSettingTestDB(t)
	s := &SettingService{}
	if err := s.saveSetting("subSupportUrl", "@par1234mehr"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSubSupportUrl()
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://t.me/par1234mehr" {
		t.Fatalf("GetSubSupportUrl() = %q, want https://t.me/par1234mehr", got)
	}
}

func TestNormalizeSubPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "/sub/"},
		{"  ", "/sub/"},
		{"/sub/", "/sub/"},
		{"sub", "/sub/"},
		{"s", "/s/"},
		{"/parham", "/parham/"},
		{"parham/", "/parham/"},
		{"//parham//sub//", "/parham/sub/"},
		{"/", "/sub/"},
	}
	for _, c := range cases {
		if got := NormalizeSubPath(c.in); got != c.want {
			t.Errorf("NormalizeSubPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestValidateSubPathSetting(t *testing.T) {
	valid := []string{"/sub/", "/s/", "/parham/", "/parham/sub/", "/my-sub_1.2~/", "/" + strings.Repeat("a", 62) + "/"}
	for _, p := range valid {
		all := &entity.AllSetting{SubPath: p, SubJsonPath: "/json/", SubClashPath: "/clash/"}
		if err := validateSubPathSetting(all); err != nil {
			t.Errorf("validateSubPathSetting(%q) = %v, want nil", p, err)
		}
		if all.SubPath != p {
			t.Errorf("validateSubPathSetting(%q) normalized to %q", p, all.SubPath)
		}
	}

	// Bare names normalize instead of erroring.
	all := &entity.AllSetting{SubPath: "parham", SubJsonPath: "/json/", SubClashPath: "/clash/"}
	if err := validateSubPathSetting(all); err != nil || all.SubPath != "/parham/" {
		t.Errorf("bare path: err=%v path=%q, want nil /parham/", err, all.SubPath)
	}
	// Empty falls back to the legacy default.
	all = &entity.AllSetting{SubJsonPath: "/json/", SubClashPath: "/clash/"}
	if err := validateSubPathSetting(all); err != nil || all.SubPath != "/sub/" {
		t.Errorf("empty path: err=%v path=%q, want nil /sub/", err, all.SubPath)
	}

	invalid := []struct {
		name string
		all  *entity.AllSetting
	}{
		{"gin wildcard", &entity.AllSetting{SubPath: "/:subid/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"gin catch-all", &entity.AllSetting{SubPath: "/*rest/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"space", &entity.AllSetting{SubPath: "/my sub/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"dot segment", &entity.AllSetting{SubPath: "/../", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"query char", &entity.AllSetting{SubPath: "/s?x/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"too long", &entity.AllSetting{SubPath: "/" + strings.Repeat("a", 63) + "/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"reserved loc", &entity.AllSetting{SubPath: "/loc/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"reserved assets", &entity.AllSetting{SubPath: "/assets/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"reserved mihomo", &entity.AllSetting{SubPath: "/mihomo/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"conflicts with json path", &entity.AllSetting{SubPath: "/json/", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
		{"conflicts with clash path after normalization", &entity.AllSetting{SubPath: "clash", SubJsonPath: "/json/", SubClashPath: "/clash/"}},
	}
	for _, c := range invalid {
		if err := validateSubPathSetting(c.all); err == nil {
			t.Errorf("%s: validateSubPathSetting(%q) = nil, want error", c.name, c.all.SubPath)
		}
	}
}

func TestGetSubPathNormalizesStoredValue(t *testing.T) {
	setupSettingTestDB(t)
	s := &SettingService{}
	if err := s.saveSetting("subPath", "parham"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSubPath()
	if err != nil {
		t.Fatal(err)
	}
	if got != "/parham/" {
		t.Fatalf("GetSubPath() = %q, want /parham/", got)
	}
}
