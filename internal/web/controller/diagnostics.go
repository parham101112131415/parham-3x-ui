package controller

import (
	"errors"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// DiagnosticsController serves the diagnostics backend (health, speed,
// DNS, public IP, port check). It is intentionally NOT wired in api.go yet;
// the integrator registers it under the authenticated /panel/api group, e.g.
//
//	diagnostics := api.Group("/diagnostics")
//	NewDiagnosticsController(diagnostics)
//
// Routes (relative to that group):
//
//	GET  /health            → service.HealthResult
//	POST /speedTest         → service.SpeedTestResult   body/query: throughput=false to skip server throughput
//	GET  /publicIp          → service.PublicIPResult    query: force=true bypasses the 5m cache
//	POST /dnsCheck          → service.DNSCheckResult    body: {"domain":"example.com"} (query ?domain= also accepted)
//	POST /portCheck         → service.PortCheckResult   body: {"port":443,"protocol":"tcp"} (query also accepted)
type DiagnosticsController struct {
	BaseController
	diagnosticsService service.DiagnosticsService
}

func NewDiagnosticsController(g *gin.RouterGroup) *DiagnosticsController {
	a := &DiagnosticsController{}
	a.initRouter(g)
	return a
}

func (a *DiagnosticsController) initRouter(g *gin.RouterGroup) {
	g.GET("/health", a.health)
	g.POST("/speedTest", a.speedTest)
	g.GET("/publicIp", a.publicIP)
	g.POST("/dnsCheck", a.dnsCheck)
	g.POST("/portCheck", a.portCheck)
}

func (a *DiagnosticsController) health(c *gin.Context) {
	result, err := a.diagnosticsService.HealthCheck(c.Request.Context(), c.Request.Host)
	jsonObj(c, result, err)
}

func (a *DiagnosticsController) speedTest(c *gin.Context) {
	includeThroughput := true
	var body struct {
		Throughput *bool `json:"throughput"`
	}
	if err := c.ShouldBindJSON(&body); err == nil && body.Throughput != nil {
		includeThroughput = *body.Throughput
	}
	if q := c.Query("throughput"); q != "" {
		includeThroughput = q != "false" && q != "0"
	}
	result, err := a.diagnosticsService.SpeedTest(c.Request.Context(), includeThroughput)
	jsonObj(c, result, err)
}

func (a *DiagnosticsController) publicIP(c *gin.Context) {
	force := c.Query("force") == "true" || c.Query("force") == "1"
	result, err := a.diagnosticsService.PublicIP(c.Request.Context(), force)
	jsonObj(c, result, err)
}

func (a *DiagnosticsController) dnsCheck(c *gin.Context) {
	var body struct {
		Domain string `json:"domain"`
	}
	_ = c.ShouldBindJSON(&body)
	domain := strings.TrimSpace(body.Domain)
	if domain == "" {
		domain = strings.TrimSpace(c.Query("domain"))
	}
	if domain == "" {
		jsonObj(c, nil, errors.New("domain is required"))
		return
	}
	result, err := a.diagnosticsService.DNSCheck(c.Request.Context(), domain)
	jsonObj(c, result, err)
}

func (a *DiagnosticsController) portCheck(c *gin.Context) {
	var body struct {
		Port     int    `json:"port"`
		Protocol string `json:"protocol"`
	}
	_ = c.ShouldBindJSON(&body)
	port := body.Port
	if port == 0 {
		port, _ = strconv.Atoi(c.Query("port"))
	}
	protocol := body.Protocol
	if protocol == "" {
		protocol = c.Query("protocol")
	}
	result, err := a.diagnosticsService.CheckPort(c.Request.Context(), port, protocol)
	jsonObj(c, result, err)
}
