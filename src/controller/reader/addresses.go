package reader

import (
	"net/netip"
	"slices"
)

// The ranges below were checked on 18 Dec 2026 against IANA's special-purpose address registries, iana-ipv4-special-registry and
// iana-ipv6-special-registry: each block that isn't globally reachable is in `never` or `private`. ::/96 and fec0::/10 aren't in the
// registries any more, and are refused all the same. The metadata addresses were checked the same day in the docs of AWS (169.254.169.254 and
// fd00:ec2::254), Alibaba Cloud (100.100.100.200) and Oracle Cloud (169.254.169.254 and fd00:c1::a9fe:a9fe).

// never is what no name may lead to, a Service in the Org's namespace neither: this host, a link-local address such as a cloud's metadata
// service, and addresses that aren't one host's.
var never = prefixes(
	"0.0.0.0/8",              // "this network"
	"127.0.0.0/8",            // loopback
	"169.254.0.0/16",         // link-local: 169.254.169.254 is the metadata service of most clouds
	"224.0.0.0/4",            // multicast
	"240.0.0.0/4",            // reserved, and the broadcast address
	"::/128",                 // unspecified
	"::1/128",                // loopback
	"fe80::/10",              // link-local
	"ff00::/8",               // multicast
	"fd00:ec2::254/128",      // AWS's metadata service over IPv6. fc00::/7 has it too, but a Service could be in that range
	"fd00:c1::a9fe:a9fe/128", // Oracle Cloud's metadata service over IPv6, for the same reason
	"100.100.100.200/32",     // Alibaba Cloud's metadata service. 100.64.0.0/10 has it too, but a Service could be in that range
)

// private is what a public name may not lead to either: private networks, which have the cluster's own addresses in most clusters, and ranges
// that are kept for other uses. Those of IPv6 that carry an IPv4 address are refused whole: the address in them could be private.
var private = prefixes(
	"10.0.0.0/8",      // private
	"100.64.0.0/10",   // shared address space, carrier-grade NAT. Alibaba Cloud's metadata service is in it
	"172.16.0.0/12",   // private
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // documentation
	"192.88.99.0/24",  // 6to4 relays
	"192.168.0.0/16",  // private
	"198.18.0.0/15",   // benchmarks
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"::/96",           // IPv4-compatible
	"::ffff:0:0/96",   // IPv4-mapped. Unmap makes these IPv4, so this is for safety only
	"64:ff9b::/96",    // NAT64
	"64:ff9b:1::/48",  // NAT64, local
	"100::/64",        // discard
	"100:0:0:1::/64",  // dummy
	"2001::/23",       // IETF protocol assignments, with Teredo and benchmarks. A few anycast addresses in it are global: no document is there
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4
	"3fff::/20",       // documentation
	"5f00::/16",       // segment routing (SRv6)
	"fc00::/7",        // unique local: private
	"fec0::/10",       // site-local, deprecated
)

func prefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, p := range s {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// refused says whether a name may lead to an address. A Service in the Org's namespace has an address of the cluster, which is in a private
// range in most clusters, so only `never` holds for it. A public name may lead to none of these, nor to the ranges that were set at installation:
// the cluster's own, where they aren't private, and the API server's public address.
func (r *Reader) refused(a netip.Addr, service bool) bool {
	a = a.Unmap().WithZone("")
	in := func(p netip.Prefix) bool { return p.Contains(a) }
	if slices.ContainsFunc(never, in) {
		return true
	}
	if service {
		return false
	}
	return slices.ContainsFunc(private, in) || slices.ContainsFunc(r.alsoRefused, in)
}
