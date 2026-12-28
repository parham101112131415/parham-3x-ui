package controller

import (
	"fmt"
	"strconv"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// ParhamOpsController serves the ops endpoints: daily traffic stats, live
// connections, and routing presets. Register with NewParhamOpsController(api)
// in APIController.initRouter (paths land under /panel/api/ops/...).
type ParhamOpsController struct {
	DailyStatsService     service.DailyStatsService
	LiveConnectionService service.LiveConnectionService
	XraySettingService    service.XraySettingService
}

func NewParhamOpsController(g *gin.RouterGroup) *ParhamOpsController {
	a := &ParhamOpsController{}
	ops := g.Group("/ops")
	ops.GET("/daily-stats", a.dailyStats)
	ops.GET("/daily-stats/csv", a.dailyStatsCSV)
	ops.GET("/live-connections", a.liveConnections)
	ops.POST("/live-connections/disconnect", a.disconnectClient)
	ops.GET("/routing-presets", a.routingPresets)
	ops.POST("/routing-presets/:preset/apply", a.applyRoutingPreset)
	ops.POST("/routing-presets/:preset/remove", a.removeRoutingPreset)
	return a
}

func queryInt(c *gin.Context, key string, fallback int) int {
	if v, err := strconv.Atoi(c.Query(key)); err == nil {
		return v
	}
	return fallback
}

// GET /panel/api/ops/daily-stats?days=30&top=10
func (a *ParhamOpsController) dailyStats(c *gin.Context) {
	stats, err := a.DailyStatsService.GetDailyStats(queryInt(c, "days", 30), queryInt(c, "top", 10), time.Now())
	jsonObj(c, stats, err)
}

// GET /panel/api/ops/daily-stats/csv?days=30
func (a *ParhamOpsController) dailyStatsCSV(c *gin.Context) {
	days := queryInt(c, "days", 30)
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"daily-stats-%dd.csv\"", days))
	if err := a.DailyStatsService.WriteDailyStatsCSV(c.Writer, days, time.Now()); err != nil {
		// Headers may already be sent; nothing better than logging via abort.
		_ = c.Error(err)
		c.Abort()
	}
}

// GET /panel/api/ops/live-connections
func (a *ParhamOpsController) liveConnections(c *gin.Context) {
	conns, err := a.LiveConnectionService.ListLiveConnections()
	jsonObj(c, conns, err)
}

// POST /panel/api/ops/live-connections/disconnect  {email} (JSON or form)
func (a *ParhamOpsController) disconnectClient(c *gin.Context) {
	email := c.PostForm("email")
	if email == "" {
		var body struct {
			Email string `json:"email"`
		}
		_ = c.ShouldBindJSON(&body)
		email = body.Email
	}
	tags, err := a.LiveConnectionService.DisconnectClient(email)
	jsonObj(c, map[string]any{"email": email, "inbounds": tags}, err)
}

// GET /panel/api/ops/routing-presets
func (a *ParhamOpsController) routingPresets(c *gin.Context) {
	presets, err := a.XraySettingService.ListRoutingPresets()
	jsonObj(c, presets, err)
}

// POST /panel/api/ops/routing-presets/:preset/apply
func (a *ParhamOpsController) applyRoutingPreset(c *gin.Context) {
	err := a.XraySettingService.ApplyRoutingPreset(c.Param("preset"))
	jsonMsg(c, "", err)
}

// POST /panel/api/ops/routing-presets/:preset/remove
func (a *ParhamOpsController) removeRoutingPreset(c *gin.Context) {
	err := a.XraySettingService.RemoveRoutingPreset(c.Param("preset"))
	jsonMsg(c, "", err)
}
