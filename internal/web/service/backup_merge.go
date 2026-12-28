package service

import (
	"encoding/json"
	"fmt"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Merge import (item 15): fold another panel's inbounds, clients and hosts
// into this panel WITHOUT wiping anything current.
//
//   - Inbounds match by remark+port+protocol; missing ones are created
//     (tag de-duplicated, node assignment dropped so they run locally).
//   - Clients match by email; existing ones are skipped (their UUID/subId
//     here win), new ones are created preserving UUID/subId and every
//     identity field. Either way the client is attached to every inbound
//     it had on the source panel (client_inbounds + settings.clients[]).
//   - Hosts match by remapped inbound+group+remark+address+port; missing
//     ones are created with remapped inbound ids, and client host-rule
//     bindings are remapped through the same id map.
//
// The source is read as raw rows so an older panel database missing newer
// columns still merges. A restore point is taken first; if Xray then fails
// to restart on the merged config, the merge is rolled back to it.

type MergeReport struct {
	InboundsCreated int      `json:"inboundsCreated"`
	InboundsMatched int      `json:"inboundsMatched"`
	ClientsCreated  int      `json:"clientsCreated"`
	ClientsSkipped  int      `json:"clientsSkipped"` // email already existed here
	Attachments     int      `json:"attachments"`    // client_inbounds rows added
	HostsCreated    int      `json:"hostsCreated"`
	HostsSkipped    int      `json:"hostsSkipped"`
	RestorePointID  string   `json:"restorePointId,omitempty"`
	RolledBack      bool     `json:"rolledBack,omitempty"`
	Notes           []string `json:"notes,omitempty"`
}

// MergeImportDB merges an uploaded panel database (plain .db, or a
// password-encrypted backup when password is given) into this panel.
func (s *ServerService) MergeImportDB(file multipart.File, password string) (*MergeReport, error) {
	backupMu.Lock()
	defer backupMu.Unlock()

	data, err := readUploadBytes(file, password)
	if err != nil {
		return nil, err
	}
	if sniffImportKind(data) != importKindSQLiteDB {
		return nil, common.NewError("merge import expects a SQLite panel database (.db) or a password-encrypted backup of one")
	}
	tmpDir, err := os.MkdirTemp("", "x-ui-merge-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	srcPath := filepath.Join(tmpDir, "source.db")
	if err := os.WriteFile(srcPath, data, 0o600); err != nil {
		return nil, err
	}
	if err := database.ValidateSQLiteDB(srcPath); err != nil {
		return nil, common.NewErrorf("Invalid or corrupt db file: %v", err)
	}
	src, err := openSourceDB(srcPath)
	if err != nil {
		return nil, err
	}
	defer func() {
		if sqlDB, err := src.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()
	if !tableExists(src, "inbounds") {
		return nil, common.NewError("this file is not a panel database (no inbounds table)")
	}

	// Source validated; snapshot before changing anything.
	snapshot, err := s.createRestorePointLocked("pre-merge")
	if err != nil {
		return nil, err
	}
	report := &MergeReport{RestorePointID: snapshot.ID}

	if err := mergeFromSource(src, report); err != nil {
		return report, err
	}
	s.inboundService.MigrateDB()
	if err := importRestartXray(s); err != nil {
		if rbErr := s.rollbackToSnapshotLocked(snapshot); rbErr != nil {
			return report, common.NewErrorf("merged, but Xray failed to restart (%v) and rollback to restore point %s also failed: %v", err, snapshot.ID, rbErr)
		}
		report.RolledBack = true
		return report, common.NewErrorf("merge rolled back: Xray failed to restart on the merged config: %v", err)
	}
	return report, nil
}

func openSourceDB(path string) (*gorm.DB, error) {
	dsn := "file:" + path + "?mode=ro&_busy_timeout=10000"
	return gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: gormlogger.Discard})
}

func tableExists(db *gorm.DB, table string) bool {
	var n int64
	err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&n).Error
	return err == nil && n > 0
}

// rawRows reads a whole table as column maps; a missing table reads as empty.
func rawRows(db *gorm.DB, table string) []map[string]any {
	if !tableExists(db, table) {
		return nil
	}
	var rows []map[string]any
	if err := db.Table(table).Find(&rows).Error; err != nil {
		logger.Warningf("Merge import: reading source table %s failed: %v", table, err)
		return nil
	}
	return rows
}

func rowInt(row map[string]any, col string) int64 {
	switch v := row[col].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case bool:
		if v {
			return 1
		}
	}
	return 0
}

func rowStr(row map[string]any, col string) string {
	switch v := row[col].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func rowBool(row map[string]any, col string) bool { return rowInt(row, col) != 0 }

func mergeFromSource(src *gorm.DB, report *MergeReport) error {
	srcInbounds := rawRows(src, "inbounds")
	srcClients := rawRows(src, "clients")
	srcClientInbounds := rawRows(src, "client_inbounds")
	srcHosts := rawRows(src, "hosts")

	// Settings clients per source inbound, keyed by email: the entry that
	// must land in the target inbound's settings.clients[].
	srcSettingsClients := map[int]map[string]map[string]any{} // srcInboundId -> email -> entry
	for _, row := range srcInbounds {
		entries := parseSettingsClients(rowStr(row, "settings"))
		byEmail := map[string]map[string]any{}
		for _, e := range entries {
			if email, _ := e["email"].(string); email != "" {
				byEmail[strings.ToLower(email)] = e
			}
		}
		srcSettingsClients[int(rowInt(row, "id"))] = byEmail
	}

	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		// ---- Inbounds: match remark+port+protocol, create missing ----
		var curInbounds []model.Inbound
		if err := tx.Find(&curInbounds).Error; err != nil {
			return err
		}
		usedTags := map[string]bool{}
		inboundByKey := map[string]int{}
		for _, ib := range curInbounds {
			usedTags[ib.Tag] = true
			inboundByKey[inboundMergeKey(ib.Remark, ib.Port, string(ib.Protocol))] = ib.Id
		}
		var firstUserId int
		_ = tx.Model(&model.User{}).Select("COALESCE(MIN(id),0)").Scan(&firstUserId).Error

		inboundIDMap := map[int]int{} // source id -> target id
		for _, row := range srcInbounds {
			srcId := int(rowInt(row, "id"))
			key := inboundMergeKey(rowStr(row, "remark"), int(rowInt(row, "port")), rowStr(row, "protocol"))
			if existing, ok := inboundByKey[key]; ok {
				inboundIDMap[srcId] = existing
				report.InboundsMatched++
				continue
			}
			tag := rowStr(row, "tag")
			if tag == "" || usedTags[tag] {
				base := tag
				if base == "" {
					base = fmt.Sprintf("in-%d-merge", rowInt(row, "port"))
				}
				tag = base
				for i := 1; usedTags[tag]; i++ {
					tag = fmt.Sprintf("%s-merge-%d", base, i)
				}
			}
			usedTags[tag] = true
			ib := &model.Inbound{
				UserId:            firstUserId,
				Up:                rowInt(row, "up"),
				Down:              rowInt(row, "down"),
				Total:             rowInt(row, "total"),
				Remark:            rowStr(row, "remark"),
				SubSortIndex:      int(rowInt(row, "sub_sort_index")),
				ExcludeFromSub:    rowBool(row, "exclude_from_sub"),
				Enable:            rowBool(row, "enable"),
				ExpiryTime:        rowInt(row, "expiry_time"),
				TrafficReset:      rowStr(row, "traffic_reset"),
				TrafficResetDay:   int(rowInt(row, "traffic_reset_day")),
				Listen:            rowStr(row, "listen"),
				Port:              int(rowInt(row, "port")),
				Protocol:          model.Protocol(rowStr(row, "protocol")),
				Settings:          stripSettingsClients(rowStr(row, "settings")),
				StreamSettings:    rowStr(row, "stream_settings"),
				Tag:               tag,
				Sniffing:          rowStr(row, "sniffing"),
				ShareAddrStrategy: rowStr(row, "share_addr_strategy"),
				ShareAddr:         rowStr(row, "share_addr"),
				DisableFlow:       rowBool(row, "disable_flow"),
				// NodeID/OriginNodeGuid deliberately dropped: merged
				// inbounds run on this panel.
			}
			if ib.TrafficReset == "" {
				ib.TrafficReset = "never"
			}
			if ib.TrafficResetDay == 0 {
				ib.TrafficResetDay = 1
			}
			if err := tx.Create(ib).Error; err != nil {
				return common.NewErrorf("create merged inbound %q: %v", ib.Remark, err)
			}
			inboundIDMap[srcId] = ib.Id
			inboundByKey[key] = ib.Id
			report.InboundsCreated++
		}

		// ---- Hosts: match remapped inbound+group+remark+address+port ----
		var curHosts []model.Host
		if err := tx.Find(&curHosts).Error; err != nil {
			return err
		}
		hostByKey := map[string]int{}
		for _, h := range curHosts {
			hostByKey[hostMergeKey(h.InboundId, h.GroupId, h.Remark, h.Address, h.Port)] = h.Id
		}
		hostIDMap := map[int]int{}
		for _, row := range srcHosts {
			srcId := int(rowInt(row, "id"))
			targetInbound, ok := inboundIDMap[int(rowInt(row, "inbound_id"))]
			if !ok {
				report.HostsSkipped++
				continue
			}
			key := hostMergeKey(targetInbound, rowStr(row, "group_id"), rowStr(row, "remark"),
				rowStr(row, "address"), int(rowInt(row, "port")))
			if existing, ok := hostByKey[key]; ok {
				hostIDMap[srcId] = existing
				report.HostsSkipped++
				continue
			}
			h := hostFromRow(row, targetInbound)
			if err := tx.Create(h).Error; err != nil {
				return common.NewErrorf("create merged host %q: %v", h.Remark, err)
			}
			hostIDMap[srcId] = h.Id
			hostByKey[key] = h.Id
			report.HostsCreated++
		}

		// ---- Clients: match email, skip existing, create preserving identity ----
		var curClients []model.ClientRecord
		if err := tx.Find(&curClients).Error; err != nil {
			return err
		}
		clientByEmail := map[string]*model.ClientRecord{}
		for i := range curClients {
			clientByEmail[strings.ToLower(curClients[i].Email)] = &curClients[i]
		}

		// Source client set = clients table ∪ settings-only clients.
		type srcClient struct {
			row   map[string]any // nil for settings-only
			entry map[string]any // a settings entry, for identity fallback
			email string
		}
		var ordered []srcClient
		seen := map[string]bool{}
		for _, row := range srcClients {
			email := rowStr(row, "email")
			if email == "" || seen[strings.ToLower(email)] {
				continue
			}
			seen[strings.ToLower(email)] = true
			ordered = append(ordered, srcClient{row: row, email: email})
		}
		for _, byEmail := range srcSettingsClients {
			for _, entry := range byEmail {
				email, _ := entry["email"].(string)
				if email == "" || seen[strings.ToLower(email)] {
					continue
				}
				seen[strings.ToLower(email)] = true
				ordered = append(ordered, srcClient{entry: entry, email: email})
			}
		}

		clientIDMap := map[int]int{} // source client id -> target client id
		targetByEmail := map[string]*model.ClientRecord{}
		for _, sc := range ordered {
			lower := strings.ToLower(sc.email)
			if existing, ok := clientByEmail[lower]; ok {
				report.ClientsSkipped++
				targetByEmail[lower] = existing
				if sc.row != nil {
					clientIDMap[int(rowInt(sc.row, "id"))] = existing.Id
				}
				continue
			}
			rec := clientRecordFromSource(sc.row, sc.entry, sc.email, hostIDMap)
			if rec.Group != "" {
				_ = tx.FirstOrCreate(&model.ClientGroup{Name: rec.Group}, model.ClientGroup{Name: rec.Group}).Error
			}
			if err := tx.Create(rec).Error; err != nil {
				return common.NewErrorf("create merged client %q: %v", sc.email, err)
			}
			report.ClientsCreated++
			clientByEmail[lower] = rec
			targetByEmail[lower] = rec
			if sc.row != nil {
				clientIDMap[int(rowInt(sc.row, "id"))] = rec.Id
			}
		}

		// ---- Attachments: client_inbounds remap + settings.clients[] ----
		// Desired (email -> set of target inbound ids) from client_inbounds
		// rows and from settings membership alike.
		desired := map[string]map[int]string{} // email -> inboundId -> flowOverride
		addDesired := func(email string, targetInbound int, flow string) {
			if email == "" || targetInbound == 0 {
				return
			}
			lower := strings.ToLower(email)
			if desired[lower] == nil {
				desired[lower] = map[int]string{}
			}
			if _, ok := desired[lower][targetInbound]; !ok {
				desired[lower][targetInbound] = flow
			}
		}
		srcClientEmailById := map[int]string{}
		for _, row := range srcClients {
			srcClientEmailById[int(rowInt(row, "id"))] = rowStr(row, "email")
		}
		for _, row := range srcClientInbounds {
			email := srcClientEmailById[int(rowInt(row, "client_id"))]
			addDesired(email, inboundIDMap[int(rowInt(row, "inbound_id"))], rowStr(row, "flow_override"))
		}
		for srcInboundId, byEmail := range srcSettingsClients {
			for _, entry := range byEmail {
				email, _ := entry["email"].(string)
				addDesired(email, inboundIDMap[srcInboundId], "")
			}
		}

		var curLinks []model.ClientInbound
		if err := tx.Find(&curLinks).Error; err != nil {
			return err
		}
		linkExists := map[[2]int]bool{}
		for _, l := range curLinks {
			linkExists[[2]int{l.ClientId, l.InboundId}] = true
		}

		// Settings entries to append, per target inbound.
		appendEntries := map[int][]map[string]any{}
		for lower, inbounds := range desired {
			rec := targetByEmail[lower]
			if rec == nil {
				continue
			}
			for targetInbound, flow := range inbounds {
				if !linkExists[[2]int{rec.Id, targetInbound}] {
					link := model.ClientInbound{ClientId: rec.Id, InboundId: targetInbound, FlowOverride: flow}
					if err := tx.Create(&link).Error; err != nil {
						return common.NewErrorf("attach merged client %q: %v", rec.Email, err)
					}
					linkExists[[2]int{rec.Id, targetInbound}] = true
					report.Attachments++
				}
				appendEntries[targetInbound] = append(appendEntries[targetInbound],
					settingsEntryForRecord(rec, flow))
			}
		}
		for inboundId, entries := range appendEntries {
			var ib model.Inbound
			if err := tx.First(&ib, inboundId).Error; err != nil {
				return err
			}
			next, changed := appendSettingsClients(ib.Settings, entries)
			if changed {
				if err := tx.Model(&model.Inbound{}).Where("id = ?", inboundId).
					Update("settings", next).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func inboundMergeKey(remark string, port int, protocol string) string {
	return fmt.Sprintf("%s\x00%d\x00%s", strings.TrimSpace(remark), port, strings.ToLower(protocol))
}

func hostMergeKey(inboundId int, groupId, remark, address string, port int) string {
	return fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%d", inboundId, groupId, remark, address, port)
}

func parseSettingsClients(settings string) []map[string]any {
	var raw map[string]any
	if err := json.Unmarshal([]byte(settings), &raw); err != nil {
		return nil
	}
	list, _ := raw["clients"].([]any)
	out := []map[string]any{}
	for _, item := range list {
		if entry, ok := item.(map[string]any); ok {
			out = append(out, entry)
		}
	}
	return out
}

// stripSettingsClients empties settings.clients[]; merged clients are
// appended back from the client records so identity stays consistent.
func stripSettingsClients(settings string) string {
	var raw map[string]any
	if err := json.Unmarshal([]byte(settings), &raw); err != nil {
		if strings.TrimSpace(settings) == "" {
			return `{"clients":[]}`
		}
		return settings
	}
	raw["clients"] = []any{}
	out, err := json.Marshal(raw)
	if err != nil {
		return settings
	}
	return string(out)
}

func appendSettingsClients(settings string, entries []map[string]any) (string, bool) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(settings), &raw); err != nil {
		raw = map[string]any{}
	}
	list, _ := raw["clients"].([]any)
	present := map[string]bool{}
	for _, item := range list {
		if entry, ok := item.(map[string]any); ok {
			if email, _ := entry["email"].(string); email != "" {
				present[strings.ToLower(email)] = true
			}
		}
	}
	changed := false
	for _, entry := range entries {
		email, _ := entry["email"].(string)
		if email == "" || present[strings.ToLower(email)] {
			continue
		}
		list = append(list, entry)
		present[strings.ToLower(email)] = true
		changed = true
	}
	if !changed {
		return settings, false
	}
	raw["clients"] = list
	out, err := json.Marshal(raw)
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// settingsEntryForRecord builds the settings.clients[] entry from the target
// client record, so an existing (skipped) client keeps this panel's UUID.
func settingsEntryForRecord(rec *model.ClientRecord, flowOverride string) map[string]any {
	entry := map[string]any{
		"email":      rec.Email,
		"enable":     rec.Enable,
		"totalGB":    rec.TotalGB,
		"expiryTime": rec.ExpiryTime,
		"limitIp":    rec.LimitIP,
		"tgId":       rec.TgID,
		"subId":      rec.SubID,
		"comment":    rec.Comment,
		"reset":      rec.Reset,
		"created_at": rec.CreatedAt,
		"updated_at": rec.UpdatedAt,
	}
	if rec.UUID != "" {
		entry["id"] = rec.UUID
	}
	if rec.Password != "" {
		entry["password"] = rec.Password
	}
	if rec.Auth != "" {
		entry["auth"] = rec.Auth
	}
	flow := rec.Flow
	if flowOverride != "" {
		flow = flowOverride
	}
	if flow != "" {
		entry["flow"] = flow
	}
	if rec.Security != "" {
		entry["security"] = rec.Security
	}
	if rec.Secret != "" {
		entry["secret"] = rec.Secret
	}
	if rec.Group != "" {
		entry["group"] = rec.Group
	}
	if len(rec.ClientHostRuleIds) > 0 {
		entry["clientHostRuleIds"] = rec.ClientHostRuleIds
	}
	return entry
}

func clientRecordFromSource(row, entry map[string]any, email string, hostIDMap map[int]int) *model.ClientRecord {
	rec := &model.ClientRecord{Email: email, Enable: true}
	if row != nil {
		rec.SubID = rowStr(row, "sub_id")
		rec.UUID = rowStr(row, "uuid")
		rec.Password = rowStr(row, "password")
		rec.Auth = rowStr(row, "auth")
		rec.Flow = rowStr(row, "flow")
		rec.Security = rowStr(row, "security")
		rec.Reverse = rowStr(row, "reverse")
		rec.PrivateKey = rowStr(row, "wg_private_key")
		rec.PublicKey = rowStr(row, "wg_public_key")
		rec.AllowedIPs = rowStr(row, "wg_allowed_ips")
		rec.PreSharedKey = rowStr(row, "wg_pre_shared_key")
		rec.ForwardedPorts = rowStr(row, "wg_forwarded_ports")
		rec.Secret = rowStr(row, "secret")
		rec.AdTag = rowStr(row, "ad_tag")
		rec.LimitIP = int(rowInt(row, "limit_ip"))
		rec.LimitSpeed = rowInt(row, "limit_speed")
		rec.IpLimitAutoDisable = rowBool(row, "ip_limit_auto_disable")
		rec.LimitHwid = int(rowInt(row, "limit_hwid"))
		rec.TotalGB = rowInt(row, "total_gb")
		rec.ExpiryTime = rowInt(row, "expiry_time")
		rec.Enable = rowBool(row, "enable")
		rec.TgID = rowInt(row, "tg_id")
		rec.Group = rowStr(row, "group_name")
		rec.Comment = rowStr(row, "comment")
		rec.Reset = int(rowInt(row, "reset"))
		rec.ResetDay = int(rowInt(row, "reset_day"))
		rec.ResetWeekday = int(rowInt(row, "reset_weekday"))
		rec.ResetMax = int(rowInt(row, "reset_max"))
		rec.TrafficReset = rowStr(row, "traffic_reset")
		rec.TrafficResetDay = int(rowInt(row, "traffic_reset_day"))
		rec.CreatedAt = rowInt(row, "created_at")
		rec.UpdatedAt = rowInt(row, "updated_at")
		if raw := rowStr(row, "client_host_rule_ids"); raw != "" {
			var ids []int
			if err := json.Unmarshal([]byte(raw), &ids); err == nil {
				for _, id := range ids {
					if mapped, ok := hostIDMap[id]; ok {
						rec.ClientHostRuleIds = append(rec.ClientHostRuleIds, mapped)
					}
				}
			}
		}
		if keepAlive := rowStr(row, "wg_keep_alive_range"); keepAlive != "" {
			rec.KeepAlive = model.KeepAliveValue(keepAlive)
		} else if n := rowInt(row, "wg_keep_alive"); n != 0 {
			rec.KeepAlive = model.KeepAliveValue(fmt.Sprintf("%d", n))
		}
	}
	if rec.TrafficReset == "" {
		rec.TrafficReset = "never"
	}
	if rec.TrafficResetDay == 0 {
		rec.TrafficResetDay = 1
	}
	// Settings-only client: identity comes from the settings entry.
	if entry != nil {
		str := func(key string) string { v, _ := entry[key].(string); return v }
		num := func(key string) int64 { v, _ := entry[key].(float64); return int64(v) }
		if rec.UUID == "" {
			rec.UUID = str("id")
		}
		if rec.SubID == "" {
			rec.SubID = str("subId")
		}
		if rec.Password == "" {
			rec.Password = str("password")
		}
		if rec.Auth == "" {
			rec.Auth = str("auth")
		}
		if rec.Flow == "" {
			rec.Flow = str("flow")
		}
		if rec.Security == "" {
			rec.Security = str("security")
		}
		if rec.Secret == "" {
			rec.Secret = str("secret")
		}
		if rec.Group == "" {
			rec.Group = str("group")
		}
		if rec.Comment == "" {
			rec.Comment = str("comment")
		}
		if rec.TotalGB == 0 {
			rec.TotalGB = num("totalGB")
		}
		if rec.ExpiryTime == 0 {
			rec.ExpiryTime = num("expiryTime")
		}
		if v, ok := entry["enable"].(bool); ok && row == nil {
			rec.Enable = v
		}
	}
	return rec
}

func hostFromRow(row map[string]any, targetInbound int) *model.Host {
	jsonList := func(col string) []string {
		var out []string
		if raw := rowStr(row, col); raw != "" {
			_ = json.Unmarshal([]byte(raw), &out)
		}
		return out
	}
	h := &model.Host{
		GroupId:                rowStr(row, "group_id"),
		InboundId:              targetInbound,
		SortOrder:              int(rowInt(row, "sort_order")),
		Remark:                 rowStr(row, "remark"),
		ServerDescription:      rowStr(row, "server_description"),
		IsDisabled:             rowBool(row, "is_disabled"),
		IsHidden:               rowBool(row, "is_hidden"),
		Tags:                   jsonList("tags"),
		Address:                rowStr(row, "address"),
		Port:                   int(rowInt(row, "port")),
		Security:               rowStr(row, "security"),
		Sni:                    rowStr(row, "sni"),
		Snis:                   jsonList("snis"),
		SniSharedRandom:        rowBool(row, "sni_shared_random"),
		HostHeader:             rowStr(row, "host_header"),
		Path:                   rowStr(row, "path"),
		Alpn:                   jsonList("alpn"),
		Fingerprint:            rowStr(row, "fingerprint"),
		CipherSuites:           rowStr(row, "cipher_suites"),
		OverrideSniFromAddress: rowBool(row, "override_sni_from_address"),
		KeepSniBlank:           rowBool(row, "keep_sni_blank"),
		PinnedPeerCertSha256:   jsonList("pinned_peer_cert_sha256"),
		VerifyPeerCertByName:   rowStr(row, "verify_peer_cert_by_name"),
		AllowInsecure:          rowBool(row, "allow_insecure"),
		EchConfigList:          rowStr(row, "ech_config_list"),
		MuxParams:              rowStr(row, "mux_params"),
		SockoptParams:          rowStr(row, "sockopt_params"),
		FinalMask:              rowStr(row, "final_mask"),
		VlessRoute:             rowStr(row, "vless_route"),
		ExcludeFromSubTypes:    jsonList("exclude_from_sub_types"),
		MihomoIpVersion:        rowStr(row, "mihomo_ip_version"),
		MihomoX25519:           rowBool(row, "mihomo_x25519"),
		ShuffleHost:            rowBool(row, "shuffle_host"),
		RandomCount:            int(rowInt(row, "random_count")),
		// NodeGuids dropped: merged hosts serve this panel's inbound.
	}
	if h.Security == "" {
		h.Security = "same"
	}
	if h.RandomCount == 0 {
		h.RandomCount = 1
	}
	return h
}
