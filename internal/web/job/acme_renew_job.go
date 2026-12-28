package job

import (
	"context"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// AcmeRenewJob is the daily Let's Encrypt auto-renew check (item 7). It is a
// no-op unless the acmeEnable setting is on; then it re-issues when the
// stored certificate is missing or expires within
// service.AcmeRenewBeforeDays (30 days).
//
// Wiring (in web.go startTask, next to the other @daily jobs):
//
//	_, _ = s.cron.AddJob("@daily", job.NewAcmeRenewJob())
//
// Renewal binds a temporary HTTP-01 listener on :80, so it fails (and logs)
// while another service owns port 80. A renewed certificate is only served
// after a panel restart, which the success log states explicitly; the job
// deliberately does not restart the panel by itself.
type AcmeRenewJob struct {
	acmeService service.AcmeService
}

// NewAcmeRenewJob creates a new ACME renewal job instance.
func NewAcmeRenewJob() *AcmeRenewJob {
	return new(AcmeRenewJob)
}

// Run performs one renewal check.
func (j *AcmeRenewJob) Run() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	renewed, err := j.acmeService.CheckAndRenew(ctx)
	if err != nil {
		logger.Warning("AcmeRenewJob: auto-renew failed: ", err)
		return
	}
	if renewed {
		logger.Warning("AcmeRenewJob: certificate renewed; restart the panel to start serving the new certificate")
	}
}
