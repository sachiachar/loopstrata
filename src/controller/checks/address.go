package checks

import (
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	fullHost = regexp.MustCompile(`^[a-z0-9_-]+([.][a-z0-9_-]+)+$`)
	ipLabel  = regexp.MustCompile(`^([0-9]+|0x[0-9a-f]*)$`)
)

const notAnAddress = "isn't an address"

// AddressError says why the platform won't read an address that an Org's team wrote; empty if it may.
//
// The platform reads it from inside the cluster, so it could reach what the team can't: another Org's Service, or the platform's own. This
// looks at the name only. What the name resolves to is for the reader: docs/CONTROLLER.md#reading-what-an-org-points-to.
func AddressError(address, org string) string {
	u, ok := split(address)
	if !ok {
		return notAnAddress
	}
	if strings.Contains(u.netloc, "@") || strings.Contains(address, `\`) {
		return "has a user name or a backslash in it"
	}
	host := strings.TrimSuffix(u.host, ".")
	if !fullHost.MatchString(host) {
		return "needs a full host name" // no IPv6, and no name of one label, such as `localhost`
	}
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	if ipLabel.MatchString(last) {
		return "is an IP address: use a name" // 10.0.0.1, and also 127.1 and 0x7f.1
	}
	if service := strings.Split(strings.TrimSuffix(host, ".cluster.local"), "."); service[len(service)-1] == "svc" {
		if len(service) < 3 || service[len(service)-2] != org {
			return "is a Service outside the Org's namespace, " + org
		}
	} else if last == "local" || last == "localhost" || last == "internal" {
		return "is a name inside the cluster or its network"
	} else if u.scheme != "https" {
		return "needs https: http is only for a Service in the Org's namespace"
	}
	// Go's own parser opens the address later. If it reads another host here, or none, what was checked isn't what's opened.
	if opened, err := url.Parse(address); err != nil || lower(opened.Hostname()) != u.host || opened.Scheme != u.scheme {
		return notAnAddress
	}
	return ""
}

var plain = regexp.MustCompile(`^([A-Za-z]+://(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?)(?:[/?#]|$)`)

// shown is an address for a message: its scheme, host and port. The rest can hold a token. One that can't be read plainly, or with an @ in it,
// isn't repeated at all.
func shown(address string) string {
	if found := plain.FindStringSubmatch(address); found != nil && !strings.Contains(address, "@") {
		return found[1]
	}
	return "url"
}

// parts of an address, as Python's urlsplit has them.
type parts struct{ scheme, netloc, host string }

// split reads an address as Python's urlsplit does, so that the two give the same sentence for the same address. ok is false where Python
// raises ValueError.
func split(address string) (u parts, ok bool) {
	rest := strings.TrimLeftFunc(address, func(r rune) bool { return r <= ' ' })
	rest = strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(rest)
	if i := strings.Index(rest, ":"); i > 0 && scheme.MatchString(rest[:i]) {
		u.scheme, rest = lower(rest[:i]), rest[i+1:]
	}
	if after, found := strings.CutPrefix(rest, "//"); found {
		u.netloc = after
		if end := strings.IndexAny(after, "/?#"); end >= 0 {
			u.netloc = after[:end]
		}
	}
	host := u.netloc[strings.LastIndex(u.netloc, "@")+1:]
	var port string
	if strings.ContainsAny(u.netloc, "[]") {
		// An IPv6 address, which is refused in any case: with a user name before it, or as no full host name.
		before, inside, opened := strings.Cut(host, "[")
		address, after, closed := strings.Cut(inside, "]")
		if !opened || !closed || before != "" || (after != "" && after[0] != ':') || !bracketed(address) {
			return u, false
		}
		host, port = address, strings.TrimPrefix(after, ":")
	} else {
		host, port, _ = strings.Cut(host, ":")
	}
	if port != "" {
		if strings.Trim(port, "0123456789") != "" {
			return u, false
		}
		if n, err := strconv.Atoi(port); err != nil || n > 65535 {
			return u, false
		}
	}
	u.host = lower(host)
	return u, true
}

var (
	scheme   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	ipFuture = regexp.MustCompile(`^v[a-fA-F0-9]+\..+$`)
)

// bracketed says whether an address may be in brackets: IPv6, or the form kept for what comes after it.
func bracketed(address string) bool {
	if strings.HasPrefix(address, "v") {
		return ipFuture.MatchString(address)
	}
	ip, err := netip.ParseAddr(address)
	return err == nil && ip.Is6()
}

// lower changes ASCII only. Elsewhere a capital can become a letter of ASCII, so a name with one isn't a host name here.
func lower(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// Shown is an address for a message or a log: its scheme, host and port. The rest can hold a token.
func Shown(address string) string { return shown(address) }
