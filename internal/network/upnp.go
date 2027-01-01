package network

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"minehost/internal/server"
)

// UPnPStatus reports the current state of UPnP router port forwarding.
type UPnPStatus struct {
	Mapped      bool   `json:"mapped"`
	Port        int    `json:"port,omitempty"`
	ExternalIP  string `json:"externalIp,omitempty"`
	Address     string `json:"address,omitempty"`
	Gateway     string `json:"gateway,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	ServiceType string `json:"serviceType,omitempty"`
}

// UPnPManager manages pure-Go SSDP discovery and IGD port mappings.
type UPnPManager struct {
	mu          sync.Mutex
	controlURL  string
	serviceType string
	gateway     string
	status      UPnPStatus
}

// NewUPnPManager creates a UPnP port-forwarding manager.
func NewUPnPManager() *UPnPManager {
	return &UPnPManager{}
}

// Status returns the current UPnP mapping state.
func (u *UPnPManager) Status() UPnPStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

// OpenPort discovers the router's UPnP IGD gateway and forwards external TCP port -> local IP:port.
func (u *UPnPManager) OpenPort(ctx context.Context, port int, description string) (UPnPStatus, error) {
	if port < 1024 || port > 65535 {
		return u.setErr(fmt.Errorf("port must be between 1024 and 65535"))
	}
	if description == "" {
		description = "MineHost Minecraft Server"
	}
	localIPs := server.LocalIPv4Addresses()
	if len(localIPs) == 0 {
		return u.setErr(fmt.Errorf("could not detect a LAN IPv4 address"))
	}
	localIP := localIPs[0]

	ctrlURL, svcType, gateway, err := u.ensureGateway(ctx)
	if err != nil {
		return u.setErr(err)
	}

	body := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:AddPortMapping xmlns:u="%s">
      <NewRemoteHost></NewRemoteHost>
      <NewExternalPort>%d</NewExternalPort>
      <NewProtocol>TCP</NewProtocol>
      <NewInternalPort>%d</NewInternalPort>
      <NewInternalClient>%s</NewInternalClient>
      <NewEnabled>1</NewEnabled>
      <NewPortMappingDescription>%s</NewPortMappingDescription>
      <NewLeaseDuration>0</NewLeaseDuration>
    </u:AddPortMapping>
  </s:Body>
</s:Envelope>`, svcType, port, port, localIP, xmlEscape(description))

	if _, err := soapCall(ctx, ctrlURL, svcType, "AddPortMapping", body); err != nil {
		return u.setErr(fmt.Errorf("router rejected UPnP port mapping: %w (try playit.gg instead if behind CGNAT or UPnP is disabled)", err))
	}

	extIP := u.fetchExternalIP(ctx, ctrlURL, svcType)
	addr := ""
	if extIP != "" {
		addr = fmt.Sprintf("%s:%d", extIP, port)
	}

	u.mu.Lock()
	u.status = UPnPStatus{
		Mapped:      true,
		Port:        port,
		ExternalIP:  extIP,
		Address:     addr,
		Gateway:     gateway,
		ServiceType: svcType,
	}
	st := u.status
	u.mu.Unlock()
	return st, nil
}

// ClosePort removes the active UPnP TCP port mapping.
func (u *UPnPManager) ClosePort(ctx context.Context, port int) (UPnPStatus, error) {
	if port <= 0 {
		u.mu.Lock()
		port = u.status.Port
		u.mu.Unlock()
	}
	if port <= 0 {
		return u.Status(), nil
	}
	ctrlURL, svcType, _, err := u.ensureGateway(ctx)
	if err != nil {
		return u.setErr(err)
	}
	body := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:DeletePortMapping xmlns:u="%s">
      <NewRemoteHost></NewRemoteHost>
      <NewExternalPort>%d</NewExternalPort>
      <NewProtocol>TCP</NewProtocol>
    </u:DeletePortMapping>
  </s:Body>
</s:Envelope>`, svcType, port)

	_, err = soapCall(ctx, ctrlURL, svcType, "DeletePortMapping", body)
	u.mu.Lock()
	u.status = UPnPStatus{Gateway: u.gateway}
	if err != nil {
		u.status.LastError = err.Error()
	}
	st := u.status
	u.mu.Unlock()
	return st, err
}

func (u *UPnPManager) setErr(err error) (UPnPStatus, error) {
	u.mu.Lock()
	u.status.LastError = err.Error()
	st := u.status
	u.mu.Unlock()
	return st, err
}

func (u *UPnPManager) ensureGateway(ctx context.Context) (ctrlURL, svcType, gateway string, err error) {
	u.mu.Lock()
	if u.controlURL != "" && u.serviceType != "" {
		c, s, g := u.controlURL, u.serviceType, u.gateway
		u.mu.Unlock()
		return c, s, g, nil
	}
	u.mu.Unlock()

	loc, err := discoverIGDLocation(ctx)
	if err != nil {
		return "", "", "", err
	}
	ctrlURL, svcType, err = fetchIGDControlURL(ctx, loc)
	if err != nil {
		return "", "", "", err
	}
	parsed, _ := url.Parse(loc)
	gateway = loc
	if parsed != nil && parsed.Host != "" {
		gateway = parsed.Host
	}
	u.mu.Lock()
	u.controlURL = ctrlURL
	u.serviceType = svcType
	u.gateway = gateway
	u.mu.Unlock()
	return ctrlURL, svcType, gateway, nil
}

func (u *UPnPManager) fetchExternalIP(ctx context.Context, ctrlURL, svcType string) string {
	body := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:GetExternalIPAddress xmlns:u="%s"></u:GetExternalIPAddress>
  </s:Body>
</s:Envelope>`, svcType)
	resp, err := soapCall(ctx, ctrlURL, svcType, "GetExternalIPAddress", body)
	if err != nil {
		return ""
	}
	return parseExternalIPResponse(resp)
}

func discoverIGDLocation(ctx context.Context) (string, error) {
	targets := []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return "", fmt.Errorf("UPnP UDP socket failed: %w", err)
	}
	defer conn.Close()

	dst, err := net.ResolveUDPAddr("udp4", "239.255.255.250:1900")
	if err != nil {
		return "", err
	}
	for _, st := range targets {
		msg := fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: %s\r\n\r\n", st)
		_, _ = conn.WriteToUDP([]byte(msg), dst)
	}

	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetReadDeadline(deadline)

	buf := make([]byte, 4096)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return "", fmt.Errorf("no UPnP router responded (enable UPnP on your router or use playit.gg)")
		}
		if loc := parseSSDPLocation(string(buf[:n])); loc != "" {
			return loc, nil
		}
	}
}

func parseSSDPLocation(packet string) string {
	for _, line := range strings.Split(strings.ReplaceAll(packet, "\r\n", "\n"), "\n") {
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(line[:idx]), "LOCATION") {
			return strings.TrimSpace(line[idx+1:])
		}
	}
	return ""
}

type igdRoot struct {
	Device igdDevice `xml:"device"`
}

type igdDevice struct {
	Services []igdService `xml:"serviceList>service"`
	Devices  []igdDevice  `xml:"deviceList>device"`
}

type igdService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

func fetchIGDControlURL(ctx context.Context, location string) (ctrlURL, svcType string, err error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, location, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("fetch router UPnP description: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return "", "", err
	}
	return parseIGDControlURL(location, data)
}

func parseIGDControlURL(location string, xmlData []byte) (string, string, error) {
	var root igdRoot
	if err := xml.Unmarshal(xmlData, &root); err != nil {
		return "", "", fmt.Errorf("parse UPnP description: %w", err)
	}
	var found igdService
	var walk func(d igdDevice)
	walk = func(d igdDevice) {
		for _, s := range d.Services {
			if strings.Contains(s.ServiceType, "WANIPConnection:") || strings.Contains(s.ServiceType, "WANPPPConnection:") {
				if found.ControlURL == "" {
					found = s
				}
			}
		}
		for _, sub := range d.Devices {
			walk(sub)
		}
	}
	walk(root.Device)
	if found.ControlURL == "" {
		return "", "", fmt.Errorf("router UPnP description lacks WANIPConnection/WANPPPConnection service")
	}
	base, err := url.Parse(location)
	if err != nil {
		return found.ControlURL, found.ServiceType, nil
	}
	rel, err := url.Parse(found.ControlURL)
	if err != nil {
		return found.ControlURL, found.ServiceType, nil
	}
	return base.ResolveReference(rel).String(), found.ServiceType, nil
}

func parseExternalIPResponse(data []byte) string {
	var env struct {
		IP string `xml:"Body>GetExternalIPAddressResponse>NewExternalIPAddress"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ""
	}
	ip := strings.TrimSpace(env.IP)
	if net.ParseIP(ip) == nil {
		return ""
	}
	return ip
}

func soapCall(ctx context.Context, ctrlURL, svcType, action, body string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, ctrlURL, bytes.NewBufferString(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, svcType, action))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return data, nil
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
