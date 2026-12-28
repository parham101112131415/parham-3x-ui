package service

import (
	"fmt"
	"strings"
	"time"
)

// CustomerMessage is the ready-to-send Persian text for one client (item 18)
// plus the structured values it was built from, so the frontend can render
// its own variant or just copy Text.
type CustomerMessage struct {
	Email            string   `json:"email"`
	SubID            string   `json:"subId"`
	SubLinks         []string `json:"subLinks"`
	TotalGB          int64    `json:"totalGB"`          // bytes, 0 = unlimited
	UsedTraffic      int64    `json:"usedTraffic"`      // bytes
	RemainingTraffic int64    `json:"remainingTraffic"` // bytes, -1 = unlimited
	ExpiryTime       int64    `json:"expiryTime"`       // unix millis, 0 = unlimited, <0 = delayed start
	ExpiryJalali     string   `json:"expiryJalali"`     // "1405/01/01", "" when no fixed date
	AutoDeleteAt     int64    `json:"autoDeleteAt"`     // test-client deadline, 0 = not a test client
	Support          string   `json:"support"`
	Text             string   `json:"text"`
}

// BuildCustomerMessage renders the copy-paste message an operator sends the
// customer: greeting, sub link, quota/remaining and Jalali expiry. support
// is free text (e.g. a Telegram @handle); when empty the literal placeholder
// {support} is left in the text for the operator to fill before sending.
func (s *ClientService) BuildCustomerMessage(inboundSvc *InboundService, host, email, support string) (*CustomerMessage, error) {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, err
	}
	var used int64
	if traffic, tErr := inboundSvc.GetClientTrafficByEmail(email); tErr == nil && traffic != nil {
		used = traffic.Up + traffic.Down
	}
	remaining := int64(-1)
	if rec.TotalGB > 0 {
		remaining = max(rec.TotalGB-used, 0)
	}
	links, _ := inboundSvc.GetSubLinks(host, rec.SubID)
	if links == nil {
		links = []string{}
	}
	support = strings.TrimSpace(support)
	msg := &CustomerMessage{
		Email:            rec.Email,
		SubID:            rec.SubID,
		SubLinks:         links,
		TotalGB:          rec.TotalGB,
		UsedTraffic:      used,
		RemainingTraffic: remaining,
		ExpiryTime:       rec.ExpiryTime,
		ExpiryJalali:     jalaliDateLabel(rec.ExpiryTime),
		AutoDeleteAt:     s.AutoDeleteAtForEmail(email),
		Support:          support,
	}
	msg.Text = renderCustomerMessage(msg)
	return msg, nil
}

func renderCustomerMessage(msg *CustomerMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "سلام %s عزیز 🌹\n", msg.Email)
	b.WriteString("اشتراک شما فعال شد. لینک اشتراک (Subscription) شما:\n")
	if len(msg.SubLinks) > 0 {
		for _, link := range msg.SubLinks {
			b.WriteString(link + "\n")
		}
	} else {
		b.WriteString("(لینک اشتراک در پنل ساخته نشده است)\n")
	}
	b.WriteString("\n📊 مشخصات اشتراک:\n")
	if msg.TotalGB > 0 {
		fmt.Fprintf(&b, "حجم کل: %s\n", formatGBFa(msg.TotalGB))
		fmt.Fprintf(&b, "حجم باقی‌مانده: %s\n", formatGBFa(msg.RemainingTraffic))
	} else {
		b.WriteString("حجم: نامحدود\n")
	}
	switch {
	case msg.ExpiryTime == 0:
		b.WriteString("تاریخ انقضا: نامحدود\n")
	case msg.ExpiryTime < 0:
		days := -msg.ExpiryTime / (24 * 60 * 60 * 1000)
		fmt.Fprintf(&b, "مدت اعتبار: %d روز از اولین اتصال\n", days)
	default:
		fmt.Fprintf(&b, "تاریخ انقضا: %s\n", msg.ExpiryJalali)
	}
	support := msg.Support
	if support == "" {
		support = "{support}"
	}
	fmt.Fprintf(&b, "\nبرای پشتیبانی با %s در ارتباط باشید. 🙏", support)
	return b.String()
}

// formatGBFa renders bytes as GiB with up to two decimals, matching the
// panel's own GB convention (1024^3).
func formatGBFa(bytes int64) string {
	gb := float64(bytes) / (1024 * 1024 * 1024)
	s := fmt.Sprintf("%.2f", gb)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s + " گیگابایت"
}

// jalaliDateLabel converts an expiry timestamp to a Jalali "YYYY/MM/DD"
// label, "" for unlimited/delayed-start. The conversion mirrors
// internal/sub's jalaliExpireDateLabel, which is unexported and cannot be
// imported here without an import cycle (sub depends on service).
func jalaliDateLabel(expiryMs int64) string {
	if expiryMs <= 0 {
		return ""
	}
	t := time.UnixMilli(expiryMs).In(time.Local)
	y, m, d := gregorianToJalali(t.Year(), int(t.Month()), t.Day())
	return fmt.Sprintf("%d/%02d/%02d", y, m, d)
}

func gregorianToJalali(gy, gm, gd int) (jy, jm, jd int) {
	a := (14 - gm) / 12
	y := gy + 4800 - a
	m := gm + 12*a - 3
	jdn := gd + (153*m+2)/5 + 365*y + y/4 - y/100 + y/400 - 32045

	// Reference: 2024-01-01 = JDN 2460311 = 1402-10-11 JAL
	days := int64(jdn - 2460311)
	jy, jm, jd = 1402, 10, 11

	for days > 0 {
		remaining := int64(jalaliMonthDays(jy, jm) - jd + 1)
		if days < remaining {
			jd += int(days)
			return
		}
		days -= remaining
		jm++
		if jm > 12 {
			jm = 1
			jy++
		}
		jd = 1
	}
	for days < 0 {
		jd += int(days)
		for jd < 1 {
			jm--
			if jm < 1 {
				jm = 12
				jy--
			}
			jd += jalaliMonthDays(jy, jm)
		}
		days = 0
	}
	return
}

func jalaliMonthDays(y, m int) int {
	if m <= 6 {
		return 31
	}
	if m <= 11 {
		return 30
	}
	if isJalaliLeap(y) {
		return 30
	}
	return 29
}

func isJalaliLeap(y int) bool {
	switch y % 33 {
	case 1, 5, 9, 13, 17, 22, 26, 30:
		return true
	}
	return false
}
