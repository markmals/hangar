package docker

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// Route flags from linux/route.h.
const (
	routeUp      = 0x1
	routeGateway = 0x2
)

var tailnetRange = netip.MustParsePrefix("100.64.0.0/10")

type defaultRoute struct {
	Interface string
	Gateway   netip.Addr
	Metric    int
}

// parseDefaultRoute finds the default route with the lowest metric in the
// format of /proc/net/route, whose addresses are little-endian hexadecimal.
func parseDefaultRoute(r io.Reader) (defaultRoute, bool, error) {
	var best defaultRoute
	found := false
	scanner := bufio.NewScanner(r)
	scanner.Scan() // the header
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 || fields[1] != "00000000" {
			continue
		}
		route, up, err := parseRouteFields(fields)
		if err != nil {
			return defaultRoute{}, false, fmt.Errorf("route %q: %w", scanner.Text(), err)
		}
		if up && (!found || route.Metric < best.Metric) {
			best, found = route, true
		}
	}
	return best, found, scanner.Err()
}

func parseRouteFields(fields []string) (defaultRoute, bool, error) {
	gateway, err := strconv.ParseUint(fields[2], 16, 32)
	if err != nil {
		return defaultRoute{}, false, fmt.Errorf("gateway: %w", err)
	}
	flags, err := strconv.ParseUint(fields[3], 16, 32)
	if err != nil {
		return defaultRoute{}, false, fmt.Errorf("flags: %w", err)
	}
	metric, err := strconv.Atoi(fields[6])
	if err != nil {
		return defaultRoute{}, false, fmt.Errorf("metric: %w", err)
	}
	var addr [4]byte
	binary.LittleEndian.PutUint32(addr[:], uint32(gateway))
	route := defaultRoute{Interface: fields[0], Gateway: netip.AddrFrom4(addr), Metric: metric}
	return route, flags&(routeUp|routeGateway) == routeUp|routeGateway, nil
}

// tailnetAddress returns the first address in Tailscale's range.
func tailnetAddress(addrs []net.Addr) (netip.Addr, bool) {
	for _, addr := range ipv4Addrs(addrs) {
		if tailnetRange.Contains(addr) {
			return addr, true
		}
	}
	return netip.Addr{}, false
}

// lanAddress returns the first IPv4 address a LAN peer can reach.
func lanAddress(addrs []net.Addr) (netip.Addr, bool) {
	for _, addr := range ipv4Addrs(addrs) {
		if !addr.IsLoopback() && !addr.IsLinkLocalUnicast() {
			return addr, true
		}
	}
	return netip.Addr{}, false
}

func ipv4Addrs(addrs []net.Addr) []netip.Addr {
	var out []netip.Addr
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if addr, ok := netip.AddrFromSlice(ipnet.IP); ok && addr.Unmap().Is4() {
			out = append(out, addr.Unmap())
		}
	}
	return out
}

// readHostNetwork finds this Linux host's gateway, LAN address and tailnet
// address.
func readHostNetwork() (hostNetwork, error) {
	var host hostNetwork
	table, err := os.Open("/proc/net/route")
	if err != nil {
		return host, err
	}
	defer table.Close()
	route, found, err := parseDefaultRoute(table)
	if err != nil {
		return host, err
	}
	if found {
		host.Gateway = route.Gateway
		if iface, err := net.InterfaceByName(route.Interface); err == nil {
			addrs, _ := iface.Addrs()
			host.LAN, _ = lanAddress(addrs)
		}
	}
	all, err := net.InterfaceAddrs()
	if err != nil {
		return host, err
	}
	host.Tailnet, _ = tailnetAddress(all)
	return host, nil
}
