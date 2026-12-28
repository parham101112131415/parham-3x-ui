package controller

import (
	"context"
	"errors"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// AcmeController serves item 7: Let's Encrypt issuance from the panel UI.
//
// Registration (in api.go initRouter, on the authenticated /panel/api group,
// next to the other New*Controller calls):
//
//	NewAcmeController(api)
//
// Routes (relative to /panel/api):
//
//	GET  /acme/status  stored domain/email/toggles + cert expiry/days left
//	POST /acme/issue   {domain, email, staging, enableAutoRenew}
//	POST /acme/renew   re-issue for the stored domain/email now
//
// Issue/renew run synchronously (HTTP-01 validation typically takes a few
// seconds, bounded by acmeIssueTimeout) and return
// {status, restartRequired: true, message}: the web/sub servers load their
// key pair at startup, so the UI must prompt for a panel restart. Issuance
// needs port 80 free and reachable from the internet with DNS pointing at
// this host; failures come back as the standard {success:false,msg} envelope
// with an operator-actionable message.
type AcmeController struct {
	BaseController
	acmeService service.AcmeService
}

const acmeIssueTimeout = 3 * time.Minute

func NewAcmeController(g *gin.RouterGroup) *AcmeController {
	a := &AcmeController{}
	acme := g.Group("/acme")
	acme.GET("/status", a.status)
	acme.POST("/issue", a.issue)
	acme.POST("/renew", a.renew)
	return a
}

func (a *AcmeController) status(c *gin.Context) {
	st, err := a.acmeService.Status()
	jsonObj(c, st, err)
}

func (a *AcmeController) issue(c *gin.Context) {
	var req service.AcmeIssueRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, "invalid request body", err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), acmeIssueTimeout)
	defer cancel()
	result, err := a.acmeService.Issue(ctx, req)
	if errors.Is(err, service.ErrAcmeInProgress) {
		jsonMsg(c, "certificate issuance already in progress", err)
		return
	}
	jsonObj(c, result, err)
}

func (a *AcmeController) renew(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), acmeIssueTimeout)
	defer cancel()
	result, err := a.acmeService.Renew(ctx)
	if errors.Is(err, service.ErrAcmeInProgress) {
		jsonMsg(c, "certificate issuance already in progress", err)
		return
	}
	jsonObj(c, result, err)
}
