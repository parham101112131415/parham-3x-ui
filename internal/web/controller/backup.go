package controller

import (
	"fmt"
	"net/http"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// Backup endpoints for items 3/4/15/16/29. Routes are registered in
// ServerController.initRouter under /panel/api/server:
//   GET  /restorePoints
//   POST /restorePoints                 (form: reason)
//   POST /restorePoints/:id/rollback
//   POST /restorePoints/:id/delete
//   GET  /exportBundle
//   POST /importBundle                  (form: db, keepHostSettings, rewriteAddress, rewriteToPublicIP)
//   POST /mergeImportDB                 (form: db, password)
//   POST /exportEncryptedDb             (form: password)
//   POST /importDB                      (existing; now also accepts form: password)

func (a *ServerController) listRestorePoints(c *gin.Context) {
	points, err := a.serverService.ListRestorePoints()
	jsonObj(c, points, err)
}

func (a *ServerController) createRestorePoint(c *gin.Context) {
	point, err := a.serverService.CreateRestorePoint(c.PostForm("reason"))
	jsonObj(c, point, err)
}

func (a *ServerController) rollbackRestorePoint(c *gin.Context) {
	if err := a.serverService.RollbackRestorePoint(c.Param("id")); err != nil {
		jsonMsg(c, "rollback restore point", err)
		return
	}
	// Users/settings may have changed under the running panel, same as importDB.
	_ = a.panelService.RestartPanel(3 * time.Second)
	jsonObj(c, "rolled back; panel is restarting", nil)
}

func (a *ServerController) deleteRestorePoint(c *gin.Context) {
	err := a.serverService.DeleteRestorePoint(c.Param("id"))
	jsonMsg(c, "delete restore point", err)
}

func (a *ServerController) exportBundle(c *gin.Context) {
	data, filename, err := a.serverService.ExportBundle()
	if err != nil {
		jsonMsg(c, "export bundle", err)
		return
	}
	if !filenameRegex.MatchString(filename) {
		_ = c.AbortWithError(http.StatusBadRequest, fmt.Errorf("invalid filename"))
		return
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", "attachment; filename="+filename)
	_, _ = c.Writer.Write(data)
}

func (a *ServerController) importBundle(c *gin.Context) {
	file, _, err := c.Request.FormFile("db")
	if err != nil {
		jsonMsg(c, "read bundle file", err)
		return
	}
	defer file.Close()
	result, err := a.serverService.ImportBundle(file, bundleImportOptions(c))
	if err != nil {
		jsonMsgObj(c, "import bundle", result, err)
		return
	}
	_ = a.panelService.RestartPanel(3 * time.Second)
	jsonObj(c, result, nil)
}

func bundleImportOptions(c *gin.Context) (opts service.BundleImportOptions) {
	opts.KeepHostSettings = c.Request.FormValue("keepHostSettings") != "false"
	opts.RewriteAddress = c.Request.FormValue("rewriteAddress")
	opts.RewriteToPublicIP = c.Request.FormValue("rewriteToPublicIP") == "true"
	return opts
}

func (a *ServerController) mergeImportDB(c *gin.Context) {
	file, _, err := c.Request.FormFile("db")
	if err != nil {
		jsonMsg(c, "read database file", err)
		return
	}
	defer file.Close()
	report, err := a.serverService.MergeImportDB(file, c.Request.FormValue("password"))
	if err != nil {
		if report != nil && report.RolledBack {
			_ = a.panelService.RestartPanel(3 * time.Second)
		}
		jsonMsgObj(c, "merge import", report, err)
		return
	}
	jsonObj(c, report, nil)
}

func (a *ServerController) exportEncryptedDb(c *gin.Context) {
	data, filename, err := a.serverService.GetEncryptedDb(c.PostForm("password"))
	if err != nil {
		jsonMsg(c, "export encrypted database", err)
		return
	}
	if !filenameRegex.MatchString(filename) {
		_ = c.AbortWithError(http.StatusBadRequest, fmt.Errorf("invalid filename"))
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", "attachment; filename="+filename)
	_, _ = c.Writer.Write(data)
}
