package service

import (
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// BulkCreateFromNamesRequest is the "paste a list of names" flow (item 35):
// one client per name, all sharing the same package and inbound set. The
// package comes from planId when set, otherwise totalGB (bytes) +
// durationDays; both zero means unlimited.
type BulkCreateFromNamesRequest struct {
	Names        []string `json:"names"`
	PlanId       int      `json:"planId,omitempty"`
	TotalGB      int64    `json:"totalGB,omitempty"` // bytes, ignored when PlanId is set
	DurationDays int      `json:"durationDays,omitempty"`
	InboundIds   []int    `json:"inboundIds"`
	Group        string   `json:"group,omitempty"`
	TestHours    float64  `json:"testHours,omitempty"`
}

type BulkCreatedClient struct {
	Email      string   `json:"email"`
	SubID      string   `json:"subId"`
	SubLinks   []string `json:"subLinks"`
	TotalGB    int64    `json:"totalGB"`
	ExpiryTime int64    `json:"expiryTime"`
}

type BulkCreateFromNamesResult struct {
	Created []BulkCreatedClient `json:"created"`
	Skipped []BulkCreateReport  `json:"skipped"`
}

// BulkCreateFromNames creates one client per name with subId = email (so the
// sub link ends with the customer's name), returning each created client with
// its sub links plus a per-name skip reason for duplicates and invalid
// names. Existing emails are skipped, never reused or overwritten. host is
// the panel host used to build sub links (resolveHost in the controller);
// links are best-effort — a client is still reported created if link
// generation is unavailable, with an empty subLinks list.
func (s *ClientService) BulkCreateFromNames(inboundSvc *InboundService, host string, req BulkCreateFromNamesRequest) (BulkCreateFromNamesResult, bool, error) {
	result := BulkCreateFromNamesResult{Created: []BulkCreatedClient{}, Skipped: []BulkCreateReport{}}
	if len(req.InboundIds) == 0 {
		return result, false, common.NewError("at least one inbound is required")
	}
	if req.PlanId > 0 {
		if _, err := (&PlanService{}).GetPlan(req.PlanId); err != nil {
			return result, false, err
		}
	}
	if req.TotalGB < 0 || req.DurationDays < 0 || req.TestHours < 0 {
		return result, false, common.NewError("totalGB, durationDays and testHours must not be negative")
	}

	seen := map[string]bool{}
	names := []string{}
	for _, raw := range req.Names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if seen[strings.ToLower(name)] {
			result.Skipped = append(result.Skipped, BulkCreateReport{Email: name, Reason: "duplicate name in list"})
			continue
		}
		seen[strings.ToLower(name)] = true
		if err := validateClientEmail(name); err != nil {
			result.Skipped = append(result.Skipped, BulkCreateReport{Email: name, Reason: err.Error()})
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return result, false, nil
	}

	// Pre-filter existing emails: BulkCreate would otherwise "reuse" a
	// same-subId identity and count it as created.
	existing := map[string]bool{}
	for start := 0; start < len(names); start += sqlInChunk {
		end := min(start+sqlInChunk, len(names))
		var rows []model.ClientRecord
		if err := database.GetDB().Select("email").
			Where("LOWER(email) IN ?", lowerAll(names[start:end])).Find(&rows).Error; err != nil {
			return result, false, err
		}
		for _, row := range rows {
			existing[strings.ToLower(row.Email)] = true
		}
	}

	nowMs := time.Now().UnixMilli()
	payloads := make([]ClientCreatePayload, 0, len(names))
	for _, name := range names {
		if existing[strings.ToLower(name)] {
			result.Skipped = append(result.Skipped, BulkCreateReport{Email: name, Reason: "email already in use: " + name})
			continue
		}
		client := model.Client{
			Email:   name,
			SubID:   name,
			Enable:  true,
			Group:   strings.TrimSpace(req.Group),
			TotalGB: req.TotalGB,
		}
		if req.PlanId == 0 && req.DurationDays > 0 {
			client.ExpiryTime = endOfDayAfter(nowMs, req.DurationDays)
		}
		payloads = append(payloads, ClientCreatePayload{
			Client:     client,
			InboundIds: req.InboundIds,
			PlanId:     req.PlanId,
			TestHours:  req.TestHours,
		})
	}
	if len(payloads) == 0 {
		return result, false, nil
	}

	bulk, needRestart, err := s.BulkCreate(inboundSvc, payloads)
	if err != nil {
		return result, needRestart, err
	}
	skippedByEmail := map[string]string{}
	for _, skip := range bulk.Skipped {
		skippedByEmail[strings.ToLower(skip.Email)] = skip.Reason
		result.Skipped = append(result.Skipped, skip)
	}
	for _, payload := range payloads {
		email := payload.Client.Email
		if _, skipped := skippedByEmail[strings.ToLower(email)]; skipped {
			continue
		}
		created := BulkCreatedClient{Email: email, SubID: email, SubLinks: []string{}}
		if rec, recErr := s.GetRecordByEmail(nil, email); recErr == nil {
			created.SubID = rec.SubID
			created.TotalGB = rec.TotalGB
			created.ExpiryTime = rec.ExpiryTime
		}
		if links, linkErr := inboundSvc.GetSubLinks(host, created.SubID); linkErr == nil && links != nil {
			created.SubLinks = links
		}
		result.Created = append(result.Created, created)
	}
	return result, needRestart, nil
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}
