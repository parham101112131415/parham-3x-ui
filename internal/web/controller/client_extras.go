package controller

import (
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// Handlers for the client/plan extras (items 18-20, 34, 35). Routes are
// registered in ClientController.initRouter alongside the existing client
// routes; all paths are under /panel/api/clients.

func (a *ClientController) bulkRenew(c *gin.Context) {
	var req service.BulkRenewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	result, needRestart, err := a.clientService.BulkRenew(&a.inboundService, req)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, result, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	notifyClientsChanged()
}

func (a *ClientController) bulkCreateFromNames(c *gin.Context) {
	var req service.BulkCreateFromNamesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	result, needRestart, err := a.clientService.BulkCreateFromNames(&a.inboundService, resolveHost(c), req)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	if needRestart || len(result.Created) > 0 || err == nil {
		notifyClientsChanged()
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, result, nil)
}

func (a *ClientController) rotateUuid(c *gin.Context) {
	result, needRestart, err := a.clientService.RotateClientCredentials(&a.inboundService, c.Param("email"))
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	if needRestart || err == nil {
		notifyClientsChanged()
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, result, nil)
}

func (a *ClientController) customerMessage(c *gin.Context) {
	msg, err := a.clientService.BuildCustomerMessage(
		&a.inboundService, resolveHost(c), c.Param("email"), c.Query("support"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, msg, nil)
}

type testClientRequest struct {
	TestHours float64 `json:"testHours"`
}

func (a *ClientController) markTestClient(c *gin.Context) {
	var req testClientRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	autoDeleteAt, needRestart, err := a.clientService.MarkTestClient(&a.inboundService, c.Param("email"), req.TestHours)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	if needRestart || err == nil {
		notifyClientsChanged()
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, gin.H{"email": c.Param("email"), "autoDeleteAt": autoDeleteAt}, nil)
}

func (a *ClientController) unmarkTestClient(c *gin.Context) {
	if err := a.clientService.UnmarkTestClient(c.Param("email")); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, gin.H{"email": c.Param("email")}, nil)
	notifyClientsChanged()
}

func (a *ClientController) listTestClients(c *gin.Context) {
	rows, err := a.clientService.ListTestClients()
	jsonObj(c, rows, err)
}
