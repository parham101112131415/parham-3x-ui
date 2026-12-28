package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Server-side session registry (item 22). The login cookie stays a
// client-side gorilla cookie, but SetLoginUser also mints a random session
// id, stores its SHA-256 hash in panel_sessions, and embeds the raw id in
// the cookie payload. GetLoginUser rejects a cookie whose id has no active
// registry row, so revoking one row ("kick") kills exactly that session.
// Cookies minted before this feature carry no id and keep working until
// they expire or the LoginEpoch moves; they simply don't appear in the list.

const (
	sessionIDKey         = "LOGIN_SID"
	remoteIPContextKey   = "remote_ip" // set by the login handler (trusted-proxy aware)
	lastSeenThrottleSecs = 60
	sessionRetentionSecs = 30 * 24 * 3600
	geoHTTPTimeout       = 3 * time.Second
	geoCacheFoundTTL     = 30 * 24 * time.Hour
	geoCacheNotFoundTTL  = 24 * time.Hour
)

// ipGeoEndpoint is the free, keyless ip-api.com lookup. A var so tests can
// point it at a local server.
var ipGeoEndpoint = "http://ip-api.com/json/%s?fields=status,country,city,isp,org"

func hashSessionID(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func newSessionID() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// CurrentSessionHash returns the registry hash of the caller's own session,
// or "" for API-token auth and legacy cookies without a session id.
func CurrentSessionHash(c *gin.Context) string {
	if _, ok := c.Get(apiAuthUserKey); ok {
		return ""
	}
	if _, ok := c.Get(sessions.DefaultKey); !ok {
		return ""
	}
	raw, _ := sessions.Default(c).Get(sessionIDKey).(string)
	if raw == "" {
		return ""
	}
	return hashSessionID(raw)
}

func requestIP(c *gin.Context) string {
	if ip := strings.TrimSpace(c.GetString(remoteIPContextKey)); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		return c.Request.RemoteAddr
	}
	return host
}

// registerSession creates the registry row for a fresh login and returns the
// raw session id to embed in the cookie. It returns "" (and login proceeds
// in legacy mode) when the DB is unavailable or the insert fails, so a
// registry problem can never lock the admin out.
func registerSession(c *gin.Context, user *model.User) string {
	db := database.GetDB()
	if db == nil {
		return ""
	}
	raw, err := newSessionID()
	if err != nil {
		logger.Warning("session: mint session id:", err)
		return ""
	}
	ua := truncate(c.Request.UserAgent(), 512)
	device, browser, osName := ParseUserAgent(ua)
	now := time.Now().Unix()
	ip := requestIP(c)
	row := model.PanelSession{
		SessionHash: hashSessionID(raw),
		UserId:      user.Id,
		Username:    user.Username,
		LoginIP:     ip,
		IP:          ip,
		UserAgent:   ua,
		Device:      device,
		Browser:     browser,
		OS:          osName,
		LoginAt:     now,
		LastSeenAt:  now,
	}
	if err := db.Create(&row).Error; err != nil {
		logger.Warning("session: register panel session:", err)
		return ""
	}
	// Opportunistic retention: drop long-dead rows so the table stays small.
	if err := db.Where("last_seen_at < ?", now-sessionRetentionSecs).
		Delete(&model.PanelSession{}).Error; err != nil {
		logger.Warning("session: prune panel sessions:", err)
	}
	go enrichSessionGeo(row.Id, ip)
	return raw
}

// revokeSessionHash marks one registry row revoked; its cookie stops
// working on the next request.
func revokeSessionHash(hash string) {
	if hash == "" {
		return
	}
	db := database.GetDB()
	if db == nil {
		return
	}
	err := db.Model(&model.PanelSession{}).
		Where("session_hash = ? AND revoked_at = 0", hash).
		Update("revoked_at", time.Now().Unix()).Error
	if err != nil {
		logger.Warning("session: revoke panel session:", err)
	}
}

// checkRegistry validates the cookie's session id against the registry and
// refreshes last-seen (throttled). Legacy cookies without an id pass.
// A presented id with no active row (kicked, pruned, or from a restored
// backup) fails closed.
func checkRegistry(c *gin.Context, user *model.User) bool {
	raw, _ := sessions.Default(c).Get(sessionIDKey).(string)
	if raw == "" {
		return true
	}
	db := database.GetDB()
	if db == nil {
		return false
	}
	var row model.PanelSession
	err := db.Where("session_hash = ?", hashSessionID(raw)).First(&row).Error
	if err != nil {
		if err != gorm.ErrRecordNotFound {
			logger.Warning("session: registry lookup:", err)
		}
		return false
	}
	if row.RevokedAt != 0 || row.UserId != user.Id {
		return false
	}
	now := time.Now().Unix()
	ip := requestIP(c)
	if now-row.LastSeenAt >= lastSeenThrottleSecs || (ip != "" && ip != row.IP) {
		updates := map[string]any{"last_seen_at": now}
		if ip != "" && ip != row.IP {
			updates["ip"] = ip
		}
		if err := db.Model(&model.PanelSession{}).Where("id = ?", row.Id).
			Updates(updates).Error; err != nil {
			logger.Warning("session: touch panel session:", err)
		} else if ip != "" && ip != row.IP {
			go enrichSessionGeo(row.Id, ip)
		}
	}
	return true
}

func truncate(s string, max int) string {
	if len(s) > max {
		return s[:max]
	}
	return s
}

// --- User-Agent parsing -------------------------------------------------

var (
	uaAndroidRe = regexp.MustCompile(`Android ([\d.]+); ([^)]+)\)`)
	uaIOSRe     = regexp.MustCompile(`(iPhone|iPad|iPod).*?OS ([\d_]+)`)
	uaWindowsRe = regexp.MustCompile(`Windows NT ([\d.]+)`)
	uaMacRe     = regexp.MustCompile(`Mac OS X ([\d_]+)`)
)

// ParseUserAgent splits a User-Agent into (device, browser, OS) display
// labels. Best-effort from what the browser declares; unknown parts are "".
func ParseUserAgent(ua string) (device, browser, osName string) {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return "", "", ""
	}
	switch {
	case strings.Contains(ua, "SamsungBrowser/"):
		browser = "Samsung Browser"
	case strings.Contains(ua, "Edg/") || strings.Contains(ua, "EdgiOS/"):
		browser = "Edge"
	case strings.Contains(ua, "OPR/") || strings.Contains(ua, "Opera"):
		browser = "Opera"
	case strings.Contains(ua, "CriOS/") || strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "FxiOS/") || strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	if m := uaAndroidRe.FindStringSubmatch(ua); m != nil {
		modelName := strings.TrimSpace(m[2])
		if i := strings.Index(modelName, ";"); i >= 0 {
			modelName = strings.TrimSpace(modelName[:i])
		}
		modelName = strings.TrimSpace(strings.TrimSuffix(modelName, " Build"))
		if i := strings.Index(modelName, " Build"); i >= 0 {
			modelName = strings.TrimSpace(modelName[:i])
		}
		if modelName == "" || strings.EqualFold(modelName, "K") {
			device = "Android"
		} else {
			device = modelName
		}
		return device, browser, "Android " + m[1]
	}
	if m := uaIOSRe.FindStringSubmatch(ua); m != nil {
		return m[1], browser, "iOS " + strings.ReplaceAll(m[2], "_", ".")
	}
	if m := uaWindowsRe.FindStringSubmatch(ua); m != nil {
		ver := map[string]string{"10.0": "10/11", "6.3": "8.1", "6.2": "8", "6.1": "7"}[m[1]]
		if ver == "" {
			ver = m[1]
		}
		return "PC", browser, "Windows " + ver
	}
	if m := uaMacRe.FindStringSubmatch(ua); m != nil {
		return "Mac", browser, "macOS " + strings.ReplaceAll(m[1], "_", ".")
	}
	if strings.Contains(ua, "Linux") {
		return "PC", browser, "Linux"
	}
	return "", browser, ""
}

// --- IP geolocation enrichment ------------------------------------------

type ipGeoResult struct {
	City, Country, ISP string
	Found              bool
}

// enrichSessionGeo fills city/country/ISP on one registry row, using the
// shared IpGeoCache table first and ip-api.com (free, no key) on a miss.
// Runs in its own goroutine; every failure is silent — the session list
// just shows the bare IP. Private/loopback IPs are never sent out.
func enrichSessionGeo(rowID int64, ip string) {
	defer func() {
		if r := recover(); r != nil {
			logger.Warning("session: geo enrich panicked:", r)
		}
	}()
	geo := lookupIPGeo(ip)
	if geo == nil || !geo.Found {
		return
	}
	db := database.GetDB()
	if db == nil {
		return
	}
	err := db.Model(&model.PanelSession{}).Where("id = ?", rowID).
		Updates(map[string]any{"city": geo.City, "country": geo.Country, "isp": geo.ISP}).Error
	if err != nil {
		logger.Warning("session: geo enrich update:", err)
	}
}

// EnrichSessionGeoAsync re-triggers enrichment for a listed row that still
// has no location (e.g. the panel was offline at login time).
func EnrichSessionGeoAsync(rowID int64, ip string) {
	go enrichSessionGeo(rowID, ip)
}

// nonPublicNets are ranges net.IP.IsPrivate misses: CGNAT and the
// documentation TEST-NETs. None of them should be sent to a geo provider.
var nonPublicNets = func() []*net.IPNet {
	var nets []*net.IPNet
	for _, cidr := range []string{"100.64.0.0/10", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24"} {
		_, n, _ := net.ParseCIDR(cidr)
		nets = append(nets, n)
	}
	return nets
}()

func isPublicIP(parsed net.IP) bool {
	if parsed == nil || parsed.IsPrivate() || parsed.IsLoopback() ||
		parsed.IsLinkLocalUnicast() || parsed.IsLinkLocalMulticast() ||
		parsed.IsMulticast() || parsed.IsUnspecified() {
		return false
	}
	for _, n := range nonPublicNets {
		if n.Contains(parsed) {
			return false
		}
	}
	return true
}

// geoInFlight dedupes concurrent enrichment for the same IP (several
// logins/list refreshes at once would otherwise race the cache insert).
var geoInFlight sync.Map // ip -> struct{}

func lookupIPGeo(ip string) *ipGeoResult {
	if !isPublicIP(net.ParseIP(ip)) {
		return nil
	}
	if _, busy := geoInFlight.LoadOrStore(ip, struct{}{}); busy {
		return nil
	}
	defer geoInFlight.Delete(ip)
	db := database.GetDB()
	if db == nil {
		return nil
	}
	now := time.Now().Unix()
	var cached model.IpGeoCache
	err := db.Where("ip = ?", ip).First(&cached).Error
	if err == nil {
		age := time.Duration(now-cached.UpdatedAt) * time.Second
		if cached.Found && cached.ISP != "" && age < geoCacheFoundTTL {
			return &ipGeoResult{City: cached.City, Country: cached.Country, ISP: cached.ISP, Found: true}
		}
		if !cached.Found && age < geoCacheNotFoundTTL {
			return &ipGeoResult{Found: false}
		}
		// Fresh location but no ISP yet (row written by the client-IP geo
		// lookup): fall through once to fill the ISP in.
	} else if err != gorm.ErrRecordNotFound {
		logger.Warning("session: geo cache read:", err)
		return nil
	}

	geo := fetchIPGeo(ip)
	if geo == nil {
		// Offline / provider down: keep any cached location, don't poison
		// the cache with a negative entry.
		if err == nil && cached.Found {
			return &ipGeoResult{City: cached.City, Country: cached.Country, ISP: cached.ISP, Found: true}
		}
		return nil
	}
	if err == nil {
		updates := map[string]any{"isp": geo.ISP, "updated_at": now}
		if geo.Found {
			updates["city"], updates["country"], updates["found"] = geo.City, geo.Country, true
		}
		if uerr := db.Model(&model.IpGeoCache{}).Where("ip = ?", ip).
			Updates(updates).Error; uerr != nil {
			logger.Warning("session: geo cache update:", uerr)
		}
	} else {
		row := model.IpGeoCache{
			IP: ip, City: geo.City, Country: geo.Country, ISP: geo.ISP,
			Found: geo.Found, UpdatedAt: now,
		}
		if cerr := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; cerr != nil {
			logger.Warning("session: geo cache insert:", cerr)
		}
	}
	return geo
}

func fetchIPGeo(ip string) *ipGeoResult {
	client := &http.Client{Timeout: geoHTTPTimeout}
	resp, err := client.Get(fmt.Sprintf(ipGeoEndpoint, ip))
	if err != nil {
		logger.Debug("session: geo provider unreachable:", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var body struct {
		Status  string `json:"status"`
		Country string `json:"country"`
		City    string `json:"city"`
		ISP     string `json:"isp"`
		Org     string `json:"org"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil
	}
	if body.Status != "success" {
		return &ipGeoResult{Found: false}
	}
	isp := body.ISP
	if isp == "" {
		isp = body.Org
	}
	return &ipGeoResult{City: body.City, Country: body.Country, ISP: isp, Found: true}
}
