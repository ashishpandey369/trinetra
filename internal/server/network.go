package server

import (
	"fmt"
	"net"
	"sort"
)

// LocalIPv4Addresses returns non-loopback IPv4 addresses on the host machine so users can share LAN join addresses.
func LocalIPv4Addresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var addrs []string
	seen := make(map[string]bool)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ifAddrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range ifAddrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() {
				continue
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLinkLocalUnicast() {
				continue
			}
			s := ip4.String()
			if !seen[s] {
				seen[s] = true
				addrs = append(addrs, s)
			}
		}
	}
	sort.Slice(addrs, func(i, j int) bool {
		pi := privateRank(addrs[i])
		pj := privateRank(addrs[j])
		if pi != pj {
			return pi < pj
		}
		return addrs[i] < addrs[j]
	})
	return addrs
}

func privateRank(ipStr string) int {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return 9
	}
	switch {
	case ip[0] == 192 && ip[1] == 168:
		return 0
	case ip[0] == 10:
		return 1
	case ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31:
		return 2
	default:
		return 3
	}
}

// IsPortAvailable checks if a TCP port can currently be bound on all interfaces.
func IsPortAvailable(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}
