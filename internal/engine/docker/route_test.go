package docker

import (
	"net"
	"net/netip"
	"strings"
	"testing"
)

const routeTable = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
wlan0	00000000	FE01A8C0	0003	0	0	600	00000000	0	0	0
eth0	00000000	0101A8C0	0003	0	0	100	00000000	0	0	0
eth0	0001A8C0	00000000	0001	0	0	100	00FFFFFF	0	0	0
docker0	000011AC	00000000	0001	0	0	0	0000FFFF	0	0	0
`

func TestDefaultRouteIsTheLowestMetricGatewayRoute(t *testing.T) {
	route, ok, err := parseDefaultRoute(strings.NewReader(routeTable))
	if err != nil || !ok {
		t.Fatalf("ok %v err %v, want a default route", ok, err)
	}
	if route.Interface != "eth0" || route.Gateway != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("route = %+v, want 192.168.1.1 via eth0", route)
	}
}

func TestRouteTableWithoutADefaultRouteHasNone(t *testing.T) {
	table := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"eth0\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n"
	_, ok, err := parseDefaultRoute(strings.NewReader(table))
	if err != nil || ok {
		t.Fatalf("ok %v err %v, want no route and no error", ok, err)
	}
}

func TestDefaultRouteThatIsDownIsIgnored(t *testing.T) {
	table := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"eth0\t00000000\t0101A8C0\t0002\t0\t0\t100\t00000000\t0\t0\t0\n"
	_, ok, err := parseDefaultRoute(strings.NewReader(table))
	if err != nil || ok {
		t.Fatalf("ok %v err %v, want a down route ignored", ok, err)
	}
}

func TestMalformedRouteTableIsAnError(t *testing.T) {
	table := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"eth0\t00000000\tnothex\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"
	if _, _, err := parseDefaultRoute(strings.NewReader(table)); err == nil {
		t.Fatal("want an error for a gateway that is not hexadecimal")
	}
}

func addrs(cidrs ...string) []net.Addr {
	var out []net.Addr
	for _, c := range cidrs {
		ip, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		ipnet.IP = ip
		out = append(out, ipnet)
	}
	return out
}

func TestTailnetAddressIsAnAddressInTheSharedRange(t *testing.T) {
	got, ok := tailnetAddress(addrs("127.0.0.1/8", "192.168.1.10/24", "fd7a:115c:a1e0::1/48", "100.101.102.103/32"))
	if !ok || got != netip.MustParseAddr("100.101.102.103") {
		t.Fatalf("tailnet = %v %v, want 100.101.102.103", got, ok)
	}
	if _, ok := tailnetAddress(addrs("127.0.0.1/8", "100.128.0.1/16")); ok {
		t.Fatal("100.128.0.1 is outside 100.64.0.0/10")
	}
}

func TestLANAddressIsTheInterfacesFirstUsableIPv4Address(t *testing.T) {
	got, ok := lanAddress(addrs("fe80::1/64", "169.254.3.4/16", "192.168.1.10/24", "192.168.1.11/24"))
	if !ok || got != netip.MustParseAddr("192.168.1.10") {
		t.Fatalf("lan = %v %v, want 192.168.1.10", got, ok)
	}
	if _, ok := lanAddress(addrs("fe80::1/64", "127.0.0.1/8")); ok {
		t.Fatal("want no LAN address among link-local and loopback addresses")
	}
}
