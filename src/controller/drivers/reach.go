package drivers

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Reach is some hosts that a sandbox may connect to, and the headers that are added to its requests there.
//
// The headers are added outside the sandbox. So an agent can use a key, and can't read it.
type Reach struct {
	Hosts []string
	Ports []int   // none is the usual one
	Plain bool    // http, and not https
	Add   []Added // a header each
}

// Added is a header whose value is replaced outside the sandbox. The agent sends the header with any value. A request without that header stays
// without it.
//
// The value comes from Secret or from Proof, and never from both.
type Added struct {
	Header, Prefix string     // such as `Authorization` and `Bearer `
	Secret         *SecretKey // the value is a key in this Secret. Or:
	Proof          string     // the value is a token that proves which sandbox calls. This is its audience: who reads the proof
}

// SecretKey is a key of a Secret.
type SecretKey struct{ Namespace, Name, Key string }

// destination is one host at one port, with http (plain) or https.
type destination struct {
	plain bool
	host  string
	port  int
}

// destinations takes a list apart: each host and port alone, with a text that says what's added there. Two lists can then be compared, in any
// order. A Service in the cluster has a short and a long name, and both become the short one.
func destinations(all []Reach) map[destination]string {
	out := map[destination]string{}
	for _, r := range all {
		ports := r.Ports
		if len(ports) == 0 {
			ports = []int{443}
			if r.Plain {
				ports = []int{80}
			}
		}
		added := slices.Clone(r.Add)
		slices.SortFunc(added, func(a, b Added) int { return cmp.Compare(strings.ToLower(a.Header), strings.ToLower(b.Header)) })
		text := ""
		for _, a := range added {
			text += fmt.Sprintf("%q %q %q %+v;", strings.ToLower(a.Header), a.Prefix, a.Proof, cmp.Or(a.Secret, &SecretKey{}))
		}
		for _, h := range r.Hosts {
			h = strings.ToLower(h)
			if short := strings.TrimSuffix(h, ".cluster.local"); strings.HasSuffix(short, ".svc") {
				h = short
			}
			for _, p := range ports {
				out[destination{r.Plain, h, p}] = text
			}
		}
	}
	return out
}

// Loses says whether a sandbox that has `have` loses something with `want`: a host, a port, or a header's value. What's only added isn't a loss.
//
// It matters because Limit leaves open connections alone. If something is taken away, the sandbox must be replaced, so that its connections end.
func Loses(have, want []Reach) bool {
	old, new := destinations(have), destinations(want)
	for at, added := range old {
		if is, there := new[at]; !there || is != added {
			return true
		}
	}
	// An exact name comes before a wildcard. So a new one with something else added changes what the wildcard gave.
	for at, added := range new {
		if _, there := old[at]; there {
			continue
		}
		for from, was := range old {
			if suffix, wild := strings.CutPrefix(from.host, "*"); wild && from.plain == at.plain && from.port == at.port && strings.HasSuffix(at.host, suffix) && was != added {
				return true
			}
		}
	}
	return false
}
