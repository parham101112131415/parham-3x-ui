package service

import (
	"strings"

	"github.com/google/uuid"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// RotateCredentialsResult reports what RotateClientCredentials changed. The
// new password/auth/secret are deliberately not echoed back: the operator
// hands the customer a fresh sub link, which carries them.
type RotateCredentialsResult struct {
	Email   string   `json:"email"`
	UUID    string   `json:"uuid"`
	Rotated []string `json:"rotated"` // subset of uuid|password|auth|secret
}

// RotateClientCredentials regenerates a client's credentials in place
// (item 34): a fresh UUID always, plus a fresh password when the client has
// one or sits on a password protocol (trojan/shadowsocks/tuic/masque), a
// fresh auth for hysteria, and a fresh MTProto secret. Quota, expiry, subId,
// group, enable state and inbound attachments are preserved by routing
// through UpdateByEmail, which rewrites the normalized clients row and every
// attached inbound's settings JSON and flags the xray restart. WireGuard /
// AmneziaWG tunnel keys are NOT rotated — they are peer identities with
// allocated addresses, not bearer tokens in a link.
//
// Shadowsocks note: the replacement password is a random hex string;
// fillProtocolDefaults inside Update swaps it for a method-correct key when
// the inbound uses a 2022 cipher, so the stored value is always valid.
func (s *ClientService) RotateClientCredentials(inboundSvc *InboundService, email string) (*RotateCredentialsResult, bool, error) {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, false, err
	}
	inboundIds, err := s.GetInboundIdsForRecord(rec.Id)
	if err != nil {
		return nil, false, err
	}
	protocols := map[model.Protocol]bool{}
	for _, id := range inboundIds {
		ib, ibErr := inboundSvc.GetInbound(id)
		if ibErr != nil {
			continue // Update will surface a genuinely broken attachment
		}
		protocols[ib.Protocol] = true
	}

	client := rec.ToClient()
	rotated := []string{"uuid"}
	client.ID = uuid.NewString()
	if client.Password != "" || protocols[model.Trojan] || protocols[model.Shadowsocks] ||
		protocols[model.TUIC] || protocols[model.MASQUE] {
		client.Password = strings.ReplaceAll(uuid.NewString(), "-", "")
		rotated = append(rotated, "password")
	}
	if client.Auth != "" || protocols[model.Hysteria] {
		client.Auth = strings.ReplaceAll(uuid.NewString(), "-", "")
		rotated = append(rotated, "auth")
	}
	if protocols[model.MTProto] {
		// Cleared, not set: fillProtocolDefaults mints a FakeTLS secret
		// fronting the attached inbound's own domain during Update.
		client.Secret = ""
		rotated = append(rotated, "secret")
	}

	needRestart, err := s.UpdateByEmail(inboundSvc, email, *client, rec.LimitHwid)
	if err != nil {
		return nil, needRestart, err
	}
	// Re-read: a shadowsocks 2022 inbound may have replaced the password, and
	// the UUID in the record is the ground truth for the response.
	fresh, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, needRestart, err
	}
	return &RotateCredentialsResult{Email: email, UUID: fresh.UUID, Rotated: rotated}, needRestart, nil
}
