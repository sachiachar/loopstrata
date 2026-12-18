package reader

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

// errNoSuchName is a name that DNS doesn't know.
var errNoSuchName = errors.New("no such name")

// found is what DNS says of one name.
type found struct {
	addresses []netip.Addr
	alias     bool // the answer had a CNAME: the name is another name's alias
}

// lookup asks DNS for a full name only, which ends in a dot. It doesn't use the search list of /etc/resolv.conf, nor /etc/hosts: a name of two
// labels such as `orders.birch` would otherwise become another Org's Service. It asks itself, and not Go's resolver, because it must see a CNAME:
// a Service of type ExternalName is one.
func (r *Reader) lookup(ctx context.Context, name string) (found, error) {
	var out found
	if !strings.HasSuffix(name, ".") {
		return out, errors.New("not a full name")
	}
	for _, t := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		got, err := r.ask(ctx, name, t)
		if err != nil {
			return out, err
		}
		out.addresses = append(out.addresses, got.addresses...)
		out.alias = out.alias || got.alias
	}
	if len(out.addresses) == 0 {
		return out, errNoSuchName
	}
	return out, nil
}

// ask asks each name server in turn, until one answers.
func (r *Reader) ask(ctx context.Context, name string, t dnsmessage.Type) (found, error) {
	if len(r.nameservers) == 0 {
		return found{}, errors.New("no name server")
	}
	var last error
	for _, server := range r.nameservers {
		got, err := r.askOne(ctx, server, name, t)
		if err == nil || errors.Is(err, errNoSuchName) {
			return got, err
		}
		last = err
	}
	return found{}, last
}

func (r *Reader) askOne(ctx context.Context, server, name string, t dnsmessage.Type) (found, error) {
	q, err := dnsmessage.NewName(name)
	if err != nil {
		return found{}, err
	}
	var id [2]byte
	_, _ = rand.Read(id[:])
	question := dnsmessage.Question{Name: q, Type: t, Class: dnsmessage.ClassINET}
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true}, Questions: []dnsmessage.Question{question}}
	packed, err := m.Pack()
	if err != nil {
		return found{}, err
	}
	answer, err := r.exchange(ctx, "udp", server, packed)
	if err != nil {
		return found{}, err
	}
	var got dnsmessage.Message
	if err := got.Unpack(answer); err != nil {
		return found{}, err
	}
	if got.Truncated { // too long for UDP
		if answer, err = r.exchange(ctx, "tcp", server, packed); err != nil {
			return found{}, err
		}
		if err := got.Unpack(answer); err != nil {
			return found{}, err
		}
	}
	if !got.Response || got.ID != m.ID || len(got.Questions) != 1 || got.Questions[0].Type != t || got.Questions[0].Class != dnsmessage.ClassINET ||
		!strings.EqualFold(got.Questions[0].Name.String(), name) {
		return found{}, errors.New("an answer to another question")
	}
	switch got.RCode {
	case dnsmessage.RCodeSuccess:
	case dnsmessage.RCodeNameError:
		return found{}, errNoSuchName
	default:
		return found{}, errors.New("the name server failed")
	}
	var out found
	for _, a := range got.Answers {
		switch b := a.Body.(type) {
		case *dnsmessage.CNAMEResource:
			out.alias = true
		case *dnsmessage.AResource:
			if t == dnsmessage.TypeA {
				out.addresses = append(out.addresses, netip.AddrFrom4(b.A))
			}
		case *dnsmessage.AAAAResource:
			if t == dnsmessage.TypeAAAA {
				out.addresses = append(out.addresses, netip.AddrFrom16(b.AAAA))
			}
		}
	}
	return out, nil
}

// exchange sends one question, and reads one answer.
func (r *Reader) exchange(ctx context.Context, network, server string, question []byte) ([]byte, error) {
	conn, err := r.dialDNS(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if network == "udp" {
		if _, err := conn.Write(question); err != nil {
			return nil, err
		}
		buf := make([]byte, 65535)
		n, err := conn.Read(buf)
		return buf[:n], err
	}
	framed := binary.BigEndian.AppendUint16(nil, uint16(len(question)))
	if _, err := conn.Write(append(framed, question...)); err != nil {
		return nil, err
	}
	var size [2]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return nil, err
	}
	buf := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err = io.ReadFull(conn, buf)
	return buf, err
}

// Nameservers is the name servers in /etc/resolv.conf, with their port. Its search list and options aren't used.
func Nameservers(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var out []string
	for line := range strings.Lines(string(b)) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			if a, err := netip.ParseAddr(fields[1]); err == nil {
				out = append(out, net.JoinHostPort(a.String(), "53"))
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New(file + " names no name server")
	}
	return out, nil
}
