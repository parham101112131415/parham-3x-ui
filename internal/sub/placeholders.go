package sub

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

type subPlaceholderData struct {
	SubID   string
	Context remarkContext
	HasCtx  bool
	Escape  bool
}

type renderedSubMetadata struct {
	Title      string
	SupportURL string
	ProfileURL string
	Announce   string
}

func renderSubPlaceholders(value string, data subPlaceholderData) string {
	if value == "" || !strings.Contains(value, "{") {
		return value
	}

	ctx := data.Context
	if !data.HasCtx {
		ctx = remarkContext{
			client: model.Client{
				SubID: data.SubID,
			},
		}
	}
	if ctx.client.SubID == "" {
		ctx.client.SubID = data.SubID
	}
	return strings.TrimSpace(expandSubMetadataVars(value, ctx, data.Escape))
}

// subMetadataTokens are the {{TOKEN}} placeholders allowed in subscription
// metadata (title, support/profile URL, announcement). Identity tokens come
// from the client record; the live tokens are computed per client at fetch
// time from the same aggregated traffic that backs Subscription-Userinfo, so
// an announcement like "📊 {{TRAFFIC_LEFT}} left · ⏳ {{DAYS_LEFT}} days"
// always shows current values in Happ/V2Box. Connection tokens
// ({{INBOUND}}, {{PROTOCOL}}, ...) stay literal: metadata is per
// subscription, not per config link.
var subMetadataTokens = map[string]bool{
	// Identity
	"EMAIL":       true,
	"USERNAME":    true,
	"ID":          true,
	"SHORT_ID":    true,
	"TELEGRAM_ID": true,
	"SUB_ID":      true,
	"COMMENT":     true,
	// Live usage / expiry (human-readable, e.g. 12.50GB; ∞ when unlimited)
	"TRAFFIC_LEFT":       true,
	"TRAFFIC_USED":       true,
	"TRAFFIC_TOTAL":      true,
	"UP":                 true,
	"DOWN":               true,
	"PERCENT_USED":       true, // "52.3%" (ASCII %; empty when unlimited)
	"USAGE_PERCENTAGE":   true, // "52.3％" remark-style variant
	"DAYS_LEFT":          true,
	"TIME_LEFT":          true,
	"EXPIRE_DATE":        true,
	"JALALI_EXPIRE_DATE": true,
	"STATUS":             true, // active | expired | depleted | disabled
	"STATUS_EMOJI":       true,
}

func expandSubMetadataVars(template string, ctx remarkContext, escape bool) string {
	return remarkVarRe.ReplaceAllStringFunc(template, func(match string) string {
		token := match[2 : len(match)-2]
		if !subMetadataTokens[token] {
			return match
		}
		value := subMetadataVarValue(token, ctx)
		if escape {
			return url.QueryEscape(value)
		}
		return value
	})
}

// subMetadataVarValue resolves one metadata token. Most delegate to the
// remark engine so announcement values match config-name values exactly;
// PERCENT_USED is metadata-only because remarks must avoid ASCII % (Happ
// drops remarks containing %25), while the base64 Announce header is safe.
func subMetadataVarValue(token string, ctx remarkContext) string {
	if token == "PERCENT_USED" {
		st := ctx.stats
		if st.Total <= 0 {
			return ""
		}
		pct := float64(st.Up+st.Down) / float64(st.Total) * 100
		if pct > 100 {
			pct = 100
		}
		return fmt.Sprintf("%.1f%%", pct)
	}
	return remarkVarValue(token, ctx)
}

func subMetadataUsesPlaceholders(values ...string) bool {
	for _, value := range values {
		if strings.Contains(value, "{") {
			return true
		}
	}
	return false
}

func (a *SUBController) metadataForSubRequest(getSubReq func() *SubService, subID, builtinURL string) renderedSubMetadata {
	profileURL := ""
	switch a.subProfileMode {
	case service.SubProfileModeBuiltin:
		profileURL = builtinURL
	case service.SubProfileModeCustom:
		profileURL = strings.TrimSpace(a.subProfileUrl)
	}
	var context remarkContext
	var hasContext bool
	if subMetadataUsesPlaceholders(a.subTitle, a.subSupportUrl, profileURL, a.subAnnounce) {
		var err error
		subReq := getSubReq()
		context, hasContext, err = subReq.subscriptionTemplateContextBySubID(subID)
		if err != nil {
			logger.Warning("sub: load template contexts for subscription metadata:", err)
		}
	}
	// Disabled modes ignore the retained custom URL and never fall back to the request URL.
	profileURL = renderSubPlaceholders(profileURL, subPlaceholderData{SubID: subID, Context: context, HasCtx: hasContext, Escape: true})
	data := subPlaceholderData{SubID: subID, Context: context, HasCtx: hasContext}
	return renderedSubMetadata{
		Title:      renderSubPlaceholders(a.subTitle, data),
		SupportURL: renderSubPlaceholders(a.subSupportUrl, subPlaceholderData{SubID: subID, Context: context, HasCtx: hasContext, Escape: true}),
		ProfileURL: profileURL,
		Announce:   renderSubPlaceholders(a.subAnnounce, data),
	}
}

// subscriptionTemplateContextBySubID builds the placeholder context for one
// subscription: identity from the first client record sharing the subId
// (stable across fetches), live stats aggregated over every record sharing
// it — the same aggregation behind Subscription-Userinfo, so announcement
// numbers never disagree with the usage bar the app renders.
func (s *SubService) subscriptionTemplateContextBySubID(subID string) (remarkContext, bool, error) {
	if subID == "" {
		return remarkContext{}, false, nil
	}
	var recs []model.ClientRecord
	err := database.GetDB().Where("sub_id = ?", subID).Order("id ASC").Find(&recs).Error
	if err != nil {
		return remarkContext{}, false, err
	}
	if len(recs) == 0 {
		return remarkContext{}, false, nil
	}
	emails := make([]string, 0, len(recs))
	anyEnabled := false
	for _, rec := range recs {
		emails = append(emails, rec.Email)
		anyEnabled = anyEnabled || rec.Enable
	}
	stats, _ := s.AggregateTrafficByEmails(emails)
	if stats.Up == 0 && stats.Down == 0 && stats.Total == 0 && stats.ExpiryTime == 0 {
		// No traffic rows yet (fresh client): synthesize limits from the
		// client records so {{TRAFFIC_TOTAL}}/{{DAYS_LEFT}} still resolve
		// instead of rendering ∞ for a limited plan.
		stats = synthesizeStatsFromRecords(recs)
	}
	// AggregateTrafficByEmails never sets Enable; the client records own it.
	stats.Enable = anyEnabled
	return remarkContext{client: *recs[0].ToClient(), stats: stats}, true, nil
}

// synthesizeStatsFromRecords folds client-record limits into one stats value
// using the same rules as AggregateTrafficByEmails: any unlimited record
// makes the total unlimited, differing expiries collapse to none, and a
// delayed-start (negative) expiry becomes now+duration.
func synthesizeStatsFromRecords(recs []model.ClientRecord) xray.ClientTraffic {
	var stats xray.ClientTraffic
	now := time.Now().UnixMilli()
	for i, rec := range recs {
		expiry := subscriptionExpiryFromClient(now, rec.ExpiryTime)
		if i == 0 {
			stats.Total = rec.TotalGB
			stats.ExpiryTime = expiry
			continue
		}
		if stats.Total == 0 || rec.TotalGB == 0 {
			stats.Total = 0
		} else {
			stats.Total += rec.TotalGB
		}
		if expiry != stats.ExpiryTime {
			stats.ExpiryTime = 0
		}
	}
	return stats
}
