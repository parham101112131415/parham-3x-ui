package controller

import (
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// PlanController serves the plan-template CRUD under /panel/api/clients/plans.
// Registered from ClientController.initRouter (api.go is shared surface);
// applying a plan to a client is POST /clients/plans/apply/:email.
type PlanController struct {
	planService    service.PlanService
	clientService  service.ClientService
	inboundService service.InboundService
	xrayService    service.XrayService
}

func NewPlanController(g *gin.RouterGroup) *PlanController {
	a := &PlanController{}
	a.initRouter(g)
	return a
}

func (a *PlanController) initRouter(g *gin.RouterGroup) {
	g.GET("/plans", a.list)
	g.POST("/plans/create", a.create)
	g.POST("/plans/update/:id", a.update)
	g.POST("/plans/delete/:id", a.delete)
	g.POST("/plans/apply/:email", a.apply)
}

func (a *PlanController) list(c *gin.Context) {
	plans, err := a.planService.ListPlans()
	jsonObj(c, plans, err)
}

func (a *PlanController) create(c *gin.Context) {
	var plan model.Plan
	if err := c.ShouldBindJSON(&plan); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if err := a.planService.CreatePlan(&plan); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, plan, nil)
	notifyClientsChanged()
}

func (a *PlanController) update(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	var plan model.Plan
	if err := c.ShouldBindJSON(&plan); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if err := a.planService.UpdatePlan(id, &plan); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	plan.Id = id
	jsonObj(c, plan, nil)
	notifyClientsChanged()
}

func (a *PlanController) delete(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if err := a.planService.DeletePlan(id); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, gin.H{"id": id}, nil)
	notifyClientsChanged()
}

type applyPlanRequest struct {
	PlanId       int    `json:"planId"`
	Mode         string `json:"mode"` // "extend" (default) | "fromNow"
	ResetTraffic bool   `json:"resetTraffic"`
}

func (a *PlanController) apply(c *gin.Context) {
	var req applyPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	result, needRestart, err := a.clientService.ApplyPlanByEmail(
		&a.inboundService, c.Param("email"), req.PlanId, req.Mode, req.ResetTraffic)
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
