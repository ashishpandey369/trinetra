package network

import "testing"

func TestParseSSDPLocation(t *testing.T) {
	pkt := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nLocation: http://192.168.1.1:5000/rootDesc.xml\r\n\r\n"
	if got := parseSSDPLocation(pkt); got != "http://192.168.1.1:5000/rootDesc.xml" {
		t.Fatalf("got %q", got)
	}
}

func TestParseIGDControlURL(t *testing.T) {
	sample := `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <device>
    <deviceList>
      <device>
        <serviceList>
          <service>
            <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
            <controlURL>/ctl/IPConn</controlURL>
          </service>
        </serviceList>
      </device>
    </deviceList>
  </device>
</root>`
	ctrl, svc, err := parseIGDControlURL("http://192.168.1.1:5000/rootDesc.xml", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if ctrl != "http://192.168.1.1:5000/ctl/IPConn" || svc != "urn:schemas-upnp-org:service:WANIPConnection:1" {
		t.Fatalf("unexpected result: %q %q", ctrl, svc)
	}
}

func TestParseExternalIPResponse(t *testing.T) {
	resp := `<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
  <s:Body>
    <u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1">
      <NewExternalIPAddress>203.0.113.42</NewExternalIPAddress>
    </u:GetExternalIPAddressResponse>
  </s:Body>
</s:Envelope>`
	if got := parseExternalIPResponse([]byte(resp)); got != "203.0.113.42" {
		t.Fatalf("got %q, want 203.0.113.42", got)
	}
}

func TestPlayitLogExtraction(t *testing.T) {
	m := NewPlayitManager(t.TempDir())
	m.inspectLine("Visit link to claim agent: https://playit.gg/claim/abc123def456")
	m.inspectLine("Tunnel ready: cool-server.gl.joinmc.link => 127.0.0.1:25565")
	st := m.Status()
	if st.ClaimURL != "https://playit.gg/claim/abc123def456" {
		t.Fatalf("unexpected claim URL: %q", st.ClaimURL)
	}
	if st.PublicAddr != "cool-server.gl.joinmc.link" {
		t.Fatalf("unexpected public addr: %q", st.PublicAddr)
	}
}
