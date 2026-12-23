package network

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

// ListRoutableIPs returns a list of routable unicast IP addresses.
func ListRoutableIPs() ([]netip.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}

	var routable []netip.Addr
	for _, iface := range interfaces {
		if iface.Name == WireGuardInterfaceName || strings.HasPrefix(iface.Name, "docker") {
			// Skip the Uncloud WireGuard and Docker interfaces.
			continue
		}
		// Docker bridge name doesn't seem to be documented but this is the source code where it is generated:
		// https://github.com/moby/moby/blob/v27.2.1/libnetwork/drivers/bridge/bridge_linux.go#L664
		if match, _ := regexp.MatchString(`br-[0-9a-f]{12}`, iface.Name); match {
			// Skip Docker bridge interfaces.
			continue
		}
		if iface.Name == "tailscale0" || iface.Name == "wt0" {
			// Skip Tailscale and NetBird (wt0) interfaces as we don't want double-tunneling. Also, MTU=1280 on
			// tailscale0 and wt0 is too small for tunneling IPv6 used for uncloud management traffic.
			// See Discord thread: https://discord.com/channels/1371726032104587335/1477823130670993408
			continue
		}

		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 || iface.Flags&net.FlagLoopback != 0 {
			// Skip interfaces:
			//  * Not administratively UP.
			//  * The operational status is not RUNNING. This is the closest equivalent to checking for NO-CARRIER.
			//  * Loopback.
			continue
		}
		// TODO: check for link/ether ifaces?

		addrs, aErr := iface.Addrs()
		if aErr != nil {
			return nil, fmt.Errorf("list unicast addresses for interface %q: %w", iface.Name, err)
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			// Includes IPv4 private address space and local IPv6 unicast address space.
			if ipNet.IP.IsGlobalUnicast() {
				ip, pErr := netip.ParseAddr(ipNet.IP.String())
				if pErr != nil {
					return nil, fmt.Errorf("parse IP address %q: %w", ipNet.IP, err)
				}
				routable = append(routable, ip)
			}
		}
	}
	return routable, nil
}

func GetPublicIP() (netip.Addr, error) {
	services := []struct {
		URL    string
		Parser func([]byte) (netip.Addr, error)
	}{
		{"https://api.ipify.org", parsePlaintextIP},
		{"https://ipinfo.io/ip", parsePlaintextIP},
		{"http://ip-api.com/line/?fields=query", parsePlaintextIP},
		{"https://api.ip2location.io/", parseIP2LocationIP},
	}

	for _, service := range services {
		if ip, err := queryIP(service.URL, service.Parser); err == nil {
			return ip, nil
		}
	}

	return netip.Addr{}, fmt.Errorf("failed to get public IP from all services")
}

func queryIP(service string, parser func([]byte) (netip.Addr, error)) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, service, nil)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("create request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("send request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("read response body: %w", err)
	}
	return parser(body)
}

func parsePlaintextIP(data []byte) (netip.Addr, error) {
	return netip.ParseAddr(strings.TrimSpace(string(data)))
}

func parseIP2LocationIP(data []byte) (netip.Addr, error) {
	var resp struct {
		IP string `json:"ip"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return netip.Addr{}, fmt.Errorf("decode ip2location.io response: %w", err)
	}
	return netip.ParseAddr(strings.TrimSpace(resp.IP))
}
