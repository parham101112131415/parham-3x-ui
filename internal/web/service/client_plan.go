package service

import (
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// Plan apply modes for ApplyPlanByEmail / client create.
const (
	// PlanApplyFromNow stamps expiry as now + duration (fresh sale / reset).
	PlanApplyFromNow = "fromNow"
	// PlanApplyExtend adds the duration on top of the remaining time: the base
	// is the current expiry when it is still in the future, otherwise now, so
	// renewing an expired client revives it for a full duration instead of
	// extending a dead date.
	PlanApplyExtend = "extend"
)

// endOfDayAfter returns 23:59:59.999 local time on the calendar day that is
// days after baseMs's day. Expiries derived from a day count land at end of
// day (item 10) so a "30 days" client bought at 15:00 does not die at 15:00
// on the last day.
func endOfDayAfter(baseMs int64, days int) int64 {
	base := time.UnixMilli(baseMs).In(time.Local)
	day := time.Date(base.Year(), base.Month(), base.Day()+days, 23, 59, 59, 999_000_000, time.Local)
	return day.UnixMilli()
}

// applyPlanValues stamps a plan's quota and expiry onto a client in place.
// TotalGB is set (not added): a plan is the package the client now holds.
// DurationDays 0 clears the expiry (unlimited); TotalGB 0 is unlimited quota.
func applyPlanValues(c *model.Client, plan *model.Plan, mode string, nowMs int64) {
	c.TotalGB = plan.TotalGB
	if plan.DurationDays <= 0 {
		c.ExpiryTime = 0
		return
	}
	base := nowMs
	if mode == PlanApplyExtend && c.ExpiryTime > nowMs {
		base = c.ExpiryTime
	}
	c.ExpiryTime = endOfDayAfter(base, plan.DurationDays)
}

// ApplyPlanResult reports the stamped values after ApplyPlanByEmail.
type ApplyPlanResult struct {
	Email      string      `json:"email"`
	Plan       *model.Plan `json:"plan"`
	Mode       string      `json:"mode"`
	TotalGB    int64       `json:"totalGB"`
	ExpiryTime int64       `json:"expiryTime"`
}

// ApplyPlanByEmail renews (or re-packages) an existing client from a plan:
// quota and expiry are set from the plan, the client is re-enabled (a renewal
// of an expired/depleted client must revive it), and optionally its used
// traffic is reset. Everything else — credentials, subId, group, inbounds —
// is preserved by routing through the normal Update path, which rewrites both
// the normalized clients row and every inbound's settings JSON.
func (s *ClientService) ApplyPlanByEmail(inboundSvc *InboundService, email string, planId int, mode string, resetTraffic bool) (*ApplyPlanResult, bool, error) {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = PlanApplyExtend
	}
	if mode != PlanApplyFromNow && mode != PlanApplyExtend {
		return nil, false, common.NewError("plan apply mode must be extend or fromNow")
	}
	plan, err := (&PlanService{}).GetPlan(planId)
	if err != nil {
		return nil, false, err
	}
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, false, err
	}
	client := rec.ToClient()
	applyPlanValues(client, plan, mode, time.Now().UnixMilli())
	client.Enable = true
	needRestart, err := s.UpdateByEmail(inboundSvc, email, *client, rec.LimitHwid)
	if err != nil {
		return nil, needRestart, err
	}
	if resetTraffic {
		nr, rErr := s.ResetTrafficByEmail(inboundSvc, email)
		needRestart = needRestart || nr
		if rErr != nil {
			return nil, needRestart, rErr
		}
	}
	return &ApplyPlanResult{
		Email:      email,
		Plan:       plan,
		Mode:       mode,
		TotalGB:    client.TotalGB,
		ExpiryTime: client.ExpiryTime,
	}, needRestart, nil
}

// BulkRenewRequest selects clients by scope and shifts them via BulkAdjust.
type BulkRenewRequest struct {
	Scope    string   `json:"scope"` // "all" | "group" | "emails"
	Group    string   `json:"group,omitempty"`
	Emails   []string `json:"emails,omitempty"`
	AddDays  int      `json:"addDays"`
	AddBytes int64    `json:"addBytes,omitempty"`
}

// BulkRenew is the renew-by-group / renew-all helper (item 20): it resolves
// the scope to an email list and reuses BulkAdjust, so unlimited-expiry /
// unlimited-traffic clients are skipped with a per-email reason exactly as in
// the manual bulk-adjust flow, and each inbound's settings are written once.
// Note the inherited BulkAdjust semantics: addDays shifts the stored expiry,
// so a client expired longer ago than addDays stays expired (use per-client
// plan apply in extend mode to revive those); clients with no expiry (0) or
// a delayed-start (negative) expiry follow BulkAdjust's rules.
func (s *ClientService) BulkRenew(inboundSvc *InboundService, req BulkRenewRequest) (BulkAdjustResult, bool, error) {
	if req.AddDays == 0 && req.AddBytes == 0 {
		return BulkAdjustResult{}, false, common.NewError("no adjustment specified: addDays or addBytes is required")
	}
	var emails []string
	switch strings.TrimSpace(req.Scope) {
	case "all":
		if err := database.GetDB().Model(&model.ClientRecord{}).
			Order("email ASC").Pluck("email", &emails).Error; err != nil {
			return BulkAdjustResult{}, false, err
		}
	case "group":
		if strings.TrimSpace(req.Group) == "" {
			return BulkAdjustResult{}, false, common.NewError("group name is required for scope=group")
		}
		var err error
		emails, err = s.EmailsByGroup(req.Group)
		if err != nil {
			return BulkAdjustResult{}, false, err
		}
	case "emails", "":
		emails = req.Emails
	default:
		return BulkAdjustResult{}, false, common.NewError("bulk renew scope must be all, group or emails")
	}
	if len(emails) == 0 {
		return BulkAdjustResult{Adjusted: 0, Skipped: []BulkAdjustReport{}}, false, nil
	}
	return s.BulkAdjust(inboundSvc, emails, req.AddDays, req.AddBytes, "", nil, "")
}
