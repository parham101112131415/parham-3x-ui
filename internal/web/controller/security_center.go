package controller

import (
	"errors"
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/session"

	"github.com/gin-gonic/gin"
)

// SecurityCenterController serves items 21-23: login-lockout status,
// the active-sessions list with kick, and the audit log.
//
// Registration (in api.go initRouter, on the authenticated /panel/api
// group, alongside the AuditMiddleware line):
//
//	api.Use(middleware.AuditMiddleware(getRemoteIp))
//	NewSecurityCenterController(api)
//
// Routes (relative to /panel/api):
//
//	GET  /security/sessions            list active sessions (current flagged)
//	POST /security/sessions/kick/:id   revoke one session
//	POST /security/sessions/kickOthers revoke all except the caller's
//	GET  /security/audit               audit log, ?page&pageSize&action&username&ip&q&from&to
//	GET  /security/loginLimiter        lockout policy + tracked/blocked pairs
//	POST /security/loginLimiter/unblock  {ip, username?} clear a lockout
type SecurityCenterController struct {
	BaseController
}

func NewSecurityCenterController(g *gin.RouterGroup) *SecurityCenterController {
	a := &SecurityCenterController{}
	sec := g.Group("/security")
	sec.GET("/sessions", a.listSessions)
	sec.POST("/sessions/kick/:id", a.kickSession)
	sec.POST("/sessions/kickOthers", a.kickOtherSessions)
	sec.GET("/audit", a.listAudit)
	sec.GET("/loginLimiter", a.loginLimiterStatus)
	sec.POST("/loginLimiter/unblock", a.loginLimiterUnblock)
	return a
}

func (a *SecurityCenterController) listSessions(c *gin.Context) {
	views, err := service.ListPanelSessions(session.CurrentSessionHash(c))
	if err == nil {
		// Lazily retry geo for rows that have no location yet (panel may
		// have been offline at login); results land for the next refresh.
		for _, v := range views {
			if v.City == "" && v.Country == "" {
				session.EnrichSessionGeoAsync(v.Id, v.IP)
			}
		}
	}
	jsonObj(c, views, err)
}

func (a *SecurityCenterController) kickSession(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		jsonObj(c, nil, errors.New("invalid session id"))
		return
	}
	row, err := service.KickPanelSession(id)
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	jsonObj(c, gin.H{"kicked": row.Id, "username": row.Username, "ip": row.IP}, nil)
}

func (a *SecurityCenterController) kickOtherSessions(c *gin.Context) {
	n, err := service.KickOtherPanelSessions(session.CurrentSessionHash(c))
	jsonObj(c, gin.H{"kicked": n}, err)
}

func (a *SecurityCenterController) listAudit(c *gin.Context) {
	atoi := func(name string) int {
		n, _ := strconv.Atoi(c.Query(name))
		return n
	}
	atoi64 := func(name string) int64 {
		n, _ := strconv.ParseInt(c.Query(name), 10, 64)
		return n
	}
	page, err := service.ListAuditLogs(service.AuditLogFilter{
		Action:   c.Query("action"),
		Username: c.Query("username"),
		IP:       c.Query("ip"),
		Search:   c.Query("q"),
		From:     atoi64("from"),
		To:       atoi64("to"),
		Page:     atoi("page"),
		PageSize: atoi("pageSize"),
	})
	jsonObj(c, page, err)
}

func (a *SecurityCenterController) loginLimiterStatus(c *gin.Context) {
	jsonObj(c, defaultLoginLimiter.status(), nil)
}

func (a *SecurityCenterController) loginLimiterUnblock(c *gin.Context) {
	var form struct {
		IP       string `json:"ip" form:"ip"`
		Username string `json:"username" form:"username"`
	}
	if err := c.ShouldBind(&form); err != nil || form.IP == "" {
		jsonObj(c, nil, errors.New("ip is required"))
		return
	}
	removed := defaultLoginLimiter.unblock(form.IP, form.Username)
	jsonObj(c, gin.H{"removed": removed}, nil)
}
