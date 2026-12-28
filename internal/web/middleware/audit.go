package middleware

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/session"

	"github.com/gin-gonic/gin"
)

// AuditMiddleware records panel changes (item 23) for mutating
// /panel/api routes, plus the backup-download GET. It must be registered
// after checkAPIAuth so the acting user is known:
//
//	api.Use(middleware.AuditMiddleware(getRemoteIp))
//
// Request bodies are never read or stored. Success comes from the HTTP
// status, refined by the panel's {"success": bool} JSON envelope when the
// response is small JSON (the panel reports many failures as 200 +
// success:false). Login/logout are recorded by their handlers instead,
// since they live outside /panel/api.
func AuditMiddleware(clientIP func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		action, target, ok := classifyAuditRoute(c)
		if !ok {
			c.Next()
			return
		}
		user := session.GetLoginUser(c)
		username, userID := "", 0
		if user != nil {
			username, userID = user.Username, user.Id
		}
		detail := ""
		if scope := c.GetString("api_token_scope"); scope != "" {
			detail = "api-token:" + scope
		}
		rec := &auditResponseWriter{ResponseWriter: c.Writer}
		c.Writer = rec
		c.Next()
		status := rec.Status()
		success := status >= 200 && status < 400
		if envSuccess, found := envelopeSuccess(rec); found {
			success = envSuccess && status < 400
		}
		service.RecordAuditLog(model.AuditLog{
			UserId:   userID,
			Username: username,
			IP:       clientIP(c),
			Action:   action,
			Target:   target,
			Method:   c.Request.Method,
			Path:     c.FullPath(),
			Status:   status,
			Success:  success,
			Detail:   detail,
		})
	}
}

// auditResponseWriter tees a bounded copy of JSON responses so the
// success envelope can be read without buffering downloads.
type auditResponseWriter struct {
	gin.ResponseWriter
	body bytes.Buffer
}

const auditBodyCap = 64 << 10

func (w *auditResponseWriter) Write(b []byte) (int, error) {
	if w.body.Len() < auditBodyCap &&
		strings.Contains(w.Header().Get("Content-Type"), "json") {
		room := auditBodyCap - w.body.Len()
		if len(b) > room {
			w.body.Write(b[:room])
		} else {
			w.body.Write(b)
		}
	}
	return w.ResponseWriter.Write(b)
}

func envelopeSuccess(rec *auditResponseWriter) (bool, bool) {
	if rec.body.Len() == 0 {
		return false, false
	}
	var env struct {
		Success *bool `json:"success"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &env); err != nil || env.Success == nil {
		return false, false
	}
	return *env.Success, true
}

// auditSkipSegments are POST routes that only read or probe; recording them
// would flood the log with noise (online checks poll constantly).
var auditSkipSegments = map[string]bool{
	"onlines": true, "onlinesByGuid": true, "lastOnline": true,
	"activeInbounds": true, "clientIps": true, "clientIpsByGuid": true,
	"clientSitesByGuid": true, "ips": true, "ipHistory": true,
	"logs": true, "amneziawglogs": true, "renewalPreview": true,
	"validateRegex": true, "testSmtp": true, "testTgBot": true,
	"testDiscord": true, "tgBotCapabilities": true, "getCertHash": true,
	"pushClientTraffics": true, "gps": true,
}

// classifyAuditRoute maps a request to (action, target, record?).
// Action is "<resource>.<verb>", e.g. client.create, inbound.delete,
// host.update, setting.update, backup.import, session.kick.
func classifyAuditRoute(c *gin.Context) (string, string, bool) {
	rel := c.FullPath()
	if i := strings.Index(rel, "/panel/api"); i >= 0 {
		rel = rel[i+len("/panel/api"):]
	}
	segments := strings.FieldsFunc(rel, func(r rune) bool { return r == '/' })
	if len(segments) == 0 {
		return "", "", false
	}
	// Backup export is a GET download; everything else audited mutates.
	if c.Request.Method == http.MethodGet {
		if rel == "/server/getDb" {
			return "backup.export", "database", true
		}
		return "", "", false
	}
	if c.Request.Method == http.MethodHead || c.Request.Method == http.MethodOptions {
		return "", "", false
	}
	for _, seg := range segments {
		if auditSkipSegments[seg] {
			return "", "", false
		}
	}
	target := auditTarget(c)

	switch {
	case rel == "/server/importDB" || rel == "/server/ghBackupImport":
		return "backup.import", "database", true
	case rel == "/server/ghBackupRun" || rel == "/backuptotgbot":
		return "backup.export", "database", true
	case strings.HasPrefix(rel, "/security/sessions/kick"):
		return "session.kick", target, true
	case strings.HasPrefix(rel, "/security/loginLimiter/unblock"):
		return "login.unblock", target, true
	case strings.HasPrefix(rel, "/setting/apiTokens/"):
		return "setting.apiToken." + auditVerb(segments), target, true
	case rel == "/setting/updateUser":
		return "setting.updateUser", target, true
	}

	resource := map[string]string{
		"clients": "client", "inbounds": "inbound", "hosts": "host",
		"setting": "setting", "xray": "xray", "server": "server",
		"nodes": "node", "subBalancers": "subBalancer",
	}[segments[0]]
	if resource == "" {
		resource = segments[0]
	}
	return resource + "." + auditVerb(segments), target, true
}

// auditVerb derives create/update/delete (or a specific verb) from the
// route segments, e.g. /clients/bulkDel -> delete, /inbounds/:id/resetTraffic
// -> resetTraffic.
func auditVerb(segments []string) string {
	for _, seg := range segments[1:] {
		if strings.HasPrefix(seg, ":") {
			continue
		}
		lower := strings.ToLower(seg)
		switch {
		case lower == "add" || lower == "create" || strings.HasSuffix(lower, "create") ||
			lower == "import" || lower == "bulkadd" || lower == "attach" || lower == "bulkattach":
			return "create"
		case strings.Contains(lower, "del") || strings.Contains(lower, "delete") ||
			lower == "remove":
			return "delete"
		case lower == "update" || strings.HasSuffix(lower, "update") ||
			lower == "setenable" || lower == "bulksetenable" || lower == "detach" ||
			lower == "bulkdetach" || lower == "reorder" || lower == "all" ||
			lower == "defaultsettings" || lower == "factorydefaults" ||
			strings.HasPrefix(lower, "set"):
			return "update"
		default:
			return seg // specific verb: resetTraffic, restartXrayService, ...
		}
	}
	return "mutate"
}

// auditTarget joins the route's identifying params (id/email/groupId/...).
// Values come from the URL path the admin already sees, never the body.
func auditTarget(c *gin.Context) string {
	var parts []string
	for _, p := range c.Params {
		if p.Value != "" {
			parts = append(parts, p.Key+"="+p.Value)
		}
	}
	return strings.Join(parts, " ")
}
