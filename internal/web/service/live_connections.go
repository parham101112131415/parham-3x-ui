package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// LiveConnectionIP is one source IP of a live client connection.
type LiveConnectionIP struct {
	IP       string     `json:"ip"`
	LastSeen int64      `json:"lastSeen"` // unix seconds, 0 = unknown
	Geo      *IpGeoInfo `json:"geo,omitempty"`
}

// LiveConnection is one online client with its live source IPs.
type LiveConnection struct {
	Email string             `json:"email"`
	IPs   []LiveConnectionIP `json:"ips"`
}

// LiveConnections is the live-connections API payload. Source says where the
// list came from: "xray-api" (the core's online-stats API, authoritative) or
// "recorded" (fallback: emails the traffic poll considers online plus their
// recorded IPs, used when xray is down or predates the online API).
type LiveConnections struct {
	Source      string           `json:"source"`
	Connections []LiveConnection `json:"connections"`
}

// LiveConnectionService lists online clients and disconnects them.
type LiveConnectionService struct {
	xrayService    XrayService
	inboundService InboundService
	// onlineUsers is a seam for tests; nil uses the real xray API.
	onlineUsers func() ([]xray.OnlineUser, bool, error)
	geoLookup   func(string) *IpGeoInfo
}

func (s *LiveConnectionService) ListLiveConnections() (*LiveConnections, error) {
	geo := s.geoLookup
	if geo == nil {
		geo = lookupIpGeo
	}
	fetch := s.onlineUsers
	if fetch == nil {
		fetch = s.xrayService.GetOnlineUsers
	}
	users, ok, err := fetch()
	if err == nil && ok {
		out := &LiveConnections{Source: "xray-api", Connections: []LiveConnection{}}
		for _, u := range users {
			conn := LiveConnection{Email: u.Email, IPs: []LiveConnectionIP{}}
			for _, e := range u.IPs {
				conn.IPs = append(conn.IPs, LiveConnectionIP{IP: e.IP, LastSeen: e.LastSeen, Geo: geo(e.IP)})
			}
			out.Connections = append(out.Connections, conn)
		}
		sortLiveConnections(out.Connections)
		return out, nil
	}
	if err != nil {
		logger.Debug("[LiveConnections] online API unavailable, using recorded IPs:", err)
	}
	out := &LiveConnections{Source: "recorded", Connections: []LiveConnection{}}
	for _, email := range s.inboundService.GetOnlineClients() {
		conn := LiveConnection{Email: email, IPs: []LiveConnectionIP{}}
		if infos, ierr := s.inboundService.GetClientIpsWithNodes(email); ierr == nil {
			for _, info := range infos {
				var lastSeen int64
				if info.Time != "" {
					if t, perr := time.ParseInLocation("2006-01-02 15:04:05", info.Time, time.Local); perr == nil {
						lastSeen = t.Unix()
					}
				}
				conn.IPs = append(conn.IPs, LiveConnectionIP{IP: info.IP, LastSeen: lastSeen, Geo: info.Geo})
			}
		}
		out.Connections = append(out.Connections, conn)
	}
	sortLiveConnections(out.Connections)
	return out, nil
}

func sortLiveConnections(conns []LiveConnection) {
	sort.Slice(conns, func(i, j int) bool { return conns[i].Email < conns[j].Email })
	for i := range conns {
		sort.Slice(conns[i].IPs, func(a, b int) bool { return conns[i].IPs[a].IP < conns[i].IPs[b].IP })
	}
}

// DisconnectClient kicks a client off every local inbound it belongs to,
// reusing the IP-limit disconnect mechanism: the credential is removed from
// the running core and re-added a moment later, so new handshakes fail
// during the window and clients must reconnect. (Xray has no API to sever
// an already-established session; a session that stays up across the window
// survives, exactly as with limit-IP enforcement.) Returns the inbound tags
// the client was disconnected from.
func (s *LiveConnectionService) DisconnectClient(email string) ([]string, error) {
	if email == "" {
		return nil, fmt.Errorf("email is required")
	}
	db := database.GetDB()
	if db == nil {
		return nil, fmt.Errorf("database not initialized")
	}
	var inbounds []model.Inbound
	if err := db.Model(&model.Inbound{}).
		Joins("JOIN client_inbounds ON client_inbounds.inbound_id = inbounds.id").
		Joins("JOIN clients ON clients.id = client_inbounds.client_id").
		Where("clients.email = ? AND inbounds.node_id IS NULL AND inbounds.enable = ?", email, true).
		Find(&inbounds).Error; err != nil {
		return nil, err
	}
	if len(inbounds) == 0 {
		return nil, fmt.Errorf("client %s not found on any enabled local inbound", email)
	}
	port := s.xrayService.GetXrayAPIPort()
	if port == 0 {
		return nil, fmt.Errorf("xray is not running")
	}
	var api xray.XrayAPI
	if err := api.Init(port); err != nil {
		return nil, fmt.Errorf("init xray api: %w", err)
	}
	defer api.Close()

	var done []string
	var firstErr error
	for i := range inbounds {
		ib := &inbounds[i]
		if err := disconnectFromInbound(&api, ib, email); err != nil {
			logger.Warningf("[LiveConnections] disconnect %s from %s failed: %v", email, ib.Tag, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		done = append(done, ib.Tag)
	}
	if len(done) == 0 {
		return nil, firstErr
	}
	return done, nil
}

// disconnectFromInbound is the limit-IP temporary-disconnect, lifted to the
// service layer so the API can invoke it on demand.
func disconnectFromInbound(api *xray.XrayAPI, inbound *model.Inbound, email string) error {
	protocol := string(inbound.Protocol)
	switch protocol {
	case "vmess", "vless", "trojan", "shadowsocks", "hysteria", "masque":
	default:
		return fmt.Errorf("disconnect is not supported for protocol %s on inbound %s", protocol, inbound.Tag)
	}
	var settings struct {
		Clients []model.Client `json:"clients"`
		Method  string         `json:"method"`
	}
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return fmt.Errorf("parse inbound settings: %w", err)
	}
	var clientConfig map[string]any
	for _, client := range settings.Clients {
		if client.Email != email {
			continue
		}
		if client.Reverse != nil {
			return fmt.Errorf("client %s has a reverse proxy config that does not survive a temporary removal", email)
		}
		raw, err := json.Marshal(client)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &clientConfig); err != nil {
			return err
		}
		break
	}
	if clientConfig == nil {
		return fmt.Errorf("client %s not in inbound %s settings", email, inbound.Tag)
	}
	if protocol == "shadowsocks" && settings.Method != "" {
		clientConfig["cipher"] = settings.Method
	}
	if err := api.RemoveUser(inbound.Tag, email); err != nil {
		return fmt.Errorf("remove user: %w", err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := api.AddUser(protocol, inbound.Tag, clientConfig); err != nil {
		// The credential is out of the core now; a restart restores it.
		(&XrayService{}).SetToNeedRestart()
		return fmt.Errorf("re-add user (xray restart scheduled): %w", err)
	}
	return nil
}
