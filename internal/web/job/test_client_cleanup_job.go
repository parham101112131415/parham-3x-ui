package job

import (
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
)

// TestClientCleanupJob deletes test clients (item 19) whose autoDeleteAt has
// passed. The client's own expiry is capped at the same moment at creation,
// so it is already disabled by the time this runs; this job removes it
// outright through the normal client-delete path.
//
// Cron wiring (web.go, not owned by this change): register alongside the
// other minute-cadence jobs in startTask, e.g.
//
//	_, _ = s.cron.AddJob("@every 1m", job.NewTestClientCleanupJob())
type TestClientCleanupJob struct {
	clientService  service.ClientService
	inboundService service.InboundService
	xrayService    service.XrayService
}

func NewTestClientCleanupJob() *TestClientCleanupJob {
	return &TestClientCleanupJob{}
}

func (j *TestClientCleanupJob) Run() {
	deleted, needRestart, err := j.clientService.CleanupExpiredTestClients(
		&j.inboundService, time.Now().UnixMilli())
	if err != nil {
		logger.Warning("test client cleanup:", err)
	}
	if len(deleted) == 0 {
		return
	}
	logger.Infof("test client cleanup: deleted %d expired test client(s): %v", len(deleted), deleted)
	if needRestart {
		j.xrayService.SetToNeedRestart()
	}
	websocket.BroadcastInvalidate(websocket.MessageTypeClients)
}
