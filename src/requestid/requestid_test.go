package requestid

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	jsonv1 "encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var writes = flag.Bool("write", false, "write tests/fixtures/request-id.json again. Only for a new format")

// The keys are made from a text, so that no key is in the repository.
func brokers(from string) *ecdh.PrivateKey {
	b := sha256.Sum256([]byte(from))
	k, err := ecdh.X25519().NewPrivateKey(b[:])
	if err != nil {
		panic(err)
	}
	return k
}

func proxys(from string) ed25519.PrivateKey {
	b := sha256.Sum256([]byte(from))
	return ed25519.NewKeyFromSeed(b[:])
}

func public(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

var (
	broker, proxy = brokers("a broker"), proxys("a proxy")
	start         = time.Unix(1797904800, 0)
	caller        = Caller{Sandbox: "acme-space/helper-1", Org: "org-uid", Agent: "agent-uid"}
)

func request() ID {
	return ID{Sandbox: caller.Sandbox, Token: "ada.s-own.token", Trace: "4bf92f3577b34da6a3ce929d0e0e4736", Issued: start.Unix(), Expires: start.Unix() + 300,
		Org: caller.Org, Agent: caller.Agent, Policy: "hash-1"}
}

func opener(t *testing.T) *Opener {
	t.Helper()
	return must(NewOpener([]*ecdh.PrivateKey{broker}, []ed25519.PublicKey{public(proxy)}, 5*time.Minute))
}

func seals(t *testing.T, id ID) string {
	t.Helper()
	return must(must(NewSealer(broker.PublicKey(), proxy)).Seal(id))
}

func refused(t *testing.T, what, why string, o *Opener, text string, by Caller, now time.Time) {
	t.Helper()
	id, err := o.Open(text, by, now)
	var r *Refused
	if id != nil || !errors.As(err, &r) || r.Why != why {
		t.Errorf("%s: %v, %#v, and not %q", what, id, err, why)
	}
	if err != nil && err.Error() != "the request's id is refused" {
		t.Errorf("%s: the caller learns more: %s", what, err)
	}
}

func TestAnIDIsOpened(t *testing.T) {
	want := request()
	seen := map[string]bool{}
	for range 3 {
		text := seals(t, want)
		id, err := opener(t).Open(text, caller, start)
		if err != nil {
			t.Fatal(err)
		}
		if len(id.JTI) != 32 || seen[id.JTI] || seen[text] {
			t.Error("two ids are the same:", id.JTI)
		}
		seen[id.JTI], seen[text] = true, true
		want.JTI = id.JTI
		if *id != want {
			t.Errorf("%+v, and not %+v", *id, want)
		}
		if strings.Contains(text, want.Token) || strings.Contains(text, "=") {
			t.Error("the text is", text)
		}
	}
	for _, eval := range []string{"candidate", "current"} {
		id := request()
		id.Eval = eval
		if got, err := opener(t).Open(seals(t, id), caller, start); err != nil || got.Eval != eval {
			t.Error(eval, got, err)
		}
	}
	// The agent can't choose the JTI's value through the proxy.
	id := request()
	id.JTI = strings.Repeat("0", 32)
	if got := must(opener(t).Open(seals(t, id), caller, start)); got.JTI == id.JTI {
		t.Error("Seal takes a JTI that it's given")
	}
}

func TestAnIDIsRefused(t *testing.T) {
	o, text := opener(t), seals(t, request())
	at := func(change func(*Caller)) Caller { c := caller; change(&c); return c }
	refused(t, "another sandbox", "sandbox", o, text, at(func(c *Caller) { c.Sandbox = "acme-space/helper-2" }), start)
	refused(t, "an Org made again", "org", o, text, at(func(c *Caller) { c.Org = "another" }), start)
	refused(t, "an Agent made again", "agent", o, text, at(func(c *Caller) { c.Agent = "another" }), start)
	refused(t, "a caller that nothing is known of", "sandbox", o, text, Caller{}, start)

	if _, err := o.Open(text, caller, start.Add(299*time.Second)); err != nil {
		t.Error("in its last second:", err)
	}
	refused(t, "too late", "expired", o, text, caller, start.Add(300*time.Second))
	if _, err := o.Open(text, caller, start.Add(-60*time.Second)); err != nil {
		t.Error("a clock that's a minute behind:", err)
	}
	refused(t, "from the future", "future", o, text, caller, start.Add(-61*time.Second))
	long := request()
	long.Expires++
	refused(t, "too long a life", "life", o, seals(t, long), caller, start)

	parts := strings.Split(text, ".")
	with := func(i int, s string) string { p := slices.Clone(parts); p[i] = s; return strings.Join(p, ".") }
	flip := func(s string) string {
		b := must(base64.RawURLEncoding.DecodeString(s))
		b[len(b)/2] ^= 1
		return base64.RawURLEncoding.EncodeToString(b)
	}
	other := must(NewSealer(brokers("another broker").PublicKey(), proxy))
	stranger := must(NewSealer(broker.PublicKey(), proxys("a stranger")))
	for what, x := range map[string][2]string{
		"nothing":                  {"", "form"},
		"another format":           {with(0, "2"), "form"},
		"a part less":              {strings.Join(parts[:4], "."), "form"},
		"a part more":              {text + ".", "form"},
		"a changed seal":           {with(3, flip(parts[3])), "signature"},
		"a changed signature":      {with(4, flip(parts[4])), "signature"},
		"no seal":                  {with(3, ""), "signature"},
		"no signature":             {with(4, ""), "signature"},
		"padding":                  {text + "==", "form"},
		"a line's end":             {text + "\n", "form"},
		"not base64":               {with(3, "*"), "form"},
		"a signature's other text": {text[:len(text)-1] + next(text[len(text)-1]), "form"},
		"an unknown broker's key":  {must(other.Seal(request())), "broker's key"},
		"an unknown proxy's key":   {must(stranger.Seal(request())), "proxy's key"},
		"the stranger's, with the proxy's name": {func() string {
			p := strings.Split(must(stranger.Seal(request())), ".")
			p[2] = parts[2]
			return strings.Join(p, ".")
		}(), "signature"},
		"a large one": {strings.Repeat("a", maxSize+1), "size"},
	} {
		refused(t, what, x[1], o, x[0], caller, start)
	}
}

// next is the letter after this one: the same bytes, with another of the bits that aren't used.
func next(c byte) string {
	const all = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	return string(all[strings.IndexByte(all, c)+1])
}

// signed makes an id as the proxy would, but with any names, info and content.
func signed(prefix, sealedFor, plain string, to *ecdh.PrivateKey, by ed25519.PrivateKey) string {
	sealed := must(hpke.Seal(must(hpke.NewDHKEMPublicKey(to.PublicKey())), hpke.HKDFSHA256(), hpke.AES256GCM(), []byte(sealedFor), []byte(plain)))
	text := prefix + "." + base64.RawURLEncoding.EncodeToString(sealed)
	return text + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(by, []byte(text)))
}

func names(b *ecdh.PrivateKey, p ed25519.PrivateKey) string {
	return "1." + name(b.PublicKey().Bytes()) + "." + name(public(p))
}

// These have a good signature. So the proxy itself is wrong, or its key was stolen.
func TestWhatTheProxyMustNotSign(t *testing.T) {
	o, prefix := opener(t), names(broker, proxy)
	info := "loopstrata request, 1: " + prefix
	id := request()
	id.JTI = strings.Repeat("ab", 16)
	good := string(must(jsonv1.Marshal(id)))
	good = strings.Replace(good, `,"eval":""`, "", 1)
	if _, err := o.Open(signed(prefix, info, good, broker, proxy), caller, start); err != nil {
		t.Fatal("the format is another one:", err)
	}
	refused(t, "sealed without the names of the keys", "seal", o, signed(prefix, "loopstrata request, 1", good, broker, proxy), caller, start)
	refused(t, "sealed with another key", "seal", o, signed(prefix, info, good, brokers("another"), proxy), caller, start)

	for what, x := range map[string][2]string{
		"not JSON":                {"{", "content"},
		"a field that's new":      {strings.Replace(good, "{", `{"limit":1,`, 1), "content"},
		"a field in another case": {strings.Replace(good, `"org"`, `"Org"`, 1), "content"},
		"a field that's twice":    {strings.Replace(good, "{", `{"sandbox":"a/b",`, 1), "content"},
		"more after it":           {good + "{}", "content"},
		"another eval":            {strings.Replace(good, "{", `{"eval":"all",`, 1), "eval"},
		"no time of issue":        {strings.Replace(good, fmt.Sprint(id.Issued), "0", 1), "times"},
		"an end before its start": {strings.Replace(good, fmt.Sprint(id.Expires), fmt.Sprint(id.Issued), 1), "times"},
		"no token":                {strings.Replace(good, id.Token, "", 1), "token"},
		"a short jti":             {strings.Replace(good, id.JTI, "abcd", 1), "content"},
		"a jti that isn't hex":    {strings.Replace(good, id.JTI, strings.Repeat("xy", 16), 1), "content"},
		"no sandbox":              {strings.Replace(good, id.Sandbox, "", 1), "content"},
		"no Org":                  {strings.Replace(good, id.Org, "", 1), "content"},
		"no Agent":                {strings.Replace(good, id.Agent, "", 1), "content"},
		"no policy":               {strings.Replace(good, id.Policy, "", 1), "content"},
		"no trace":                {strings.Replace(good, id.Trace, "", 1), "content"},
	} {
		if x[0] == good {
			t.Fatal(what, "changes nothing")
		}
		refused(t, what, x[1], o, signed(prefix, info, x[0], broker, proxy), caller, start)
	}
}

func TestSealRefuses(t *testing.T) {
	s := must(NewSealer(broker.PublicKey(), proxy))
	for what, change := range map[string]func(*ID){
		"no token": func(id *ID) { id.Token = "" }, "no sandbox": func(id *ID) { id.Sandbox = "" }, "no Org": func(id *ID) { id.Org = "" },
		"no Agent": func(id *ID) { id.Agent = "" }, "no policy": func(id *ID) { id.Policy = "" }, "no trace": func(id *ID) { id.Trace = "" },
		"no end": func(id *ID) { id.Expires = 0 }, "another eval": func(id *ID) { id.Eval = "all" },
		"a token that's too large": func(id *ID) { id.Token = strings.Repeat("a", 9<<10) },
		"a token that isn't text":  func(id *ID) { id.Token = "ada\xff" },
	} {
		id := request()
		change(&id)
		if text, err := s.Seal(id); err == nil || text != "" || strings.Contains(err.Error(), "ada") {
			t.Error(what, text, err)
		}
	}
}

// Each key is replaced as docs/AGENT-PROXY.md#the-requests-id says: the broker has two of it meanwhile.
func TestAKeyIsReplaced(t *testing.T) {
	newBroker, newProxy := brokers("the next broker"), proxys("the next proxy")
	from := map[string]string{}
	for b, bk := range map[string]*ecdh.PrivateKey{"old": broker, "new": newBroker} {
		for p, pk := range map[string]ed25519.PrivateKey{"old": proxy, "new": newProxy} {
			from[b+" "+p] = must(must(NewSealer(bk.PublicKey(), pk)).Seal(request()))
		}
	}
	both := must(NewOpener([]*ecdh.PrivateKey{broker, newBroker}, []ed25519.PublicKey{public(proxy), public(newProxy)}, 5*time.Minute))
	after := must(NewOpener([]*ecdh.PrivateKey{newBroker}, []ed25519.PublicKey{public(newProxy)}, 5*time.Minute))
	for name, text := range from {
		if _, err := both.Open(text, caller, start); err != nil {
			t.Error(name, err)
		}
	}
	if _, err := after.Open(from["new new"], caller, start); err != nil {
		t.Error(err)
	}
	refused(t, "a broker's key that was removed", "broker's key", after, from["old new"], caller, start)
	refused(t, "a proxy's key that was removed", "proxy's key", after, from["new old"], caller, start)

	// While there are two, an id that names the other key isn't opened, though both are known and the signature is good.
	p := strings.Split(from["old old"], ".")
	p[1] = name(newBroker.PublicKey().Bytes())
	text := strings.Join(p[:4], ".")
	refused(t, "another broker's name", "seal", both, text+"."+base64.RawURLEncoding.EncodeToString(ed25519.Sign(proxy, []byte(text))), caller, start)
	p = strings.Split(from["old old"], ".")
	p[2] = name(public(newProxy))
	text = strings.Join(p[:4], ".")
	refused(t, "signed again by the other proxy's key", "seal", both, text+"."+base64.RawURLEncoding.EncodeToString(ed25519.Sign(newProxy, []byte(text))), caller, start)

	k := must(NewSealer(broker.PublicKey(), proxy)).Keys()
	if want := strings.Split(from["old old"], ".")[1:3]; k != (Keys{want[0], want[1]}) || len(k.Broker) != 8 || len(k.Proxy) != 8 {
		t.Error("the keys' names are", k)
	}
}

func TestTheLargestTokenFits(t *testing.T) {
	id := request()
	id.Token = strings.Repeat("a", 8<<10)
	id.Sandbox = strings.Repeat("a", 63) + "/" + strings.Repeat("b", 63)
	id.Org, id.Agent = "3f9c21ab-0000-4000-8000-000000000001", "77aa01c2-0000-4000-8000-000000000002"
	id.Policy, id.Eval = "sha256:"+strings.Repeat("0", 64), "candidate"
	text := seals(t, id)
	t.Log(len(text), "bytes")
	if _, err := opener(t).Open(text, Caller{id.Sandbox, id.Org, id.Agent}, start); err != nil {
		t.Error(err)
	}
}

func little(n *big.Int) []byte {
	b := n.FillBytes(make([]byte, 32))
	slices.Reverse(b)
	return b
}

func number(s string) *big.Int { n, _ := new(big.Int).SetString(s, 10); return n }

// The points of small order, as RFC 7748 and libsodium have them, also in the ways to write them that aren't the shortest.
func TestKeysOfSmallOrder(t *testing.T) {
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	near := []*big.Int{big.NewInt(0), big.NewInt(1), new(big.Int).Sub(p, big.NewInt(1)), p, new(big.Int).Add(p, big.NewInt(1))}
	x := append(slices.Clone(near), number("325606250916557431795983626356110631294008115727848805560023387167927233504"),
		number("39382357235489614581723060781553021112529911719440698176882885853963445705823"))
	for _, n := range x {
		k := must(ecdh.X25519().NewPublicKey(little(n)))
		if _, err := NewSealer(k, proxy); err == nil {
			t.Error("the broker's key", n)
		}
		if _, err := BrokerPublic(inPEM("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(k)))); err == nil {
			t.Error("a file with the broker's key", n)
		}
	}
	eighth := number("55188659117513257062467267217118295137698188065244968500265048394206261417927") // the points of order 8 have this y, or minus it
	y := append(slices.Clone(near), eighth, new(big.Int).Sub(p, eighth))
	for _, n := range y {
		for _, sign := range []byte{0, 0x80} {
			k := ed25519.PublicKey(little(n))
			k[31] |= sign
			if _, err := NewOpener([]*ecdh.PrivateKey{broker}, []ed25519.PublicKey{k}, time.Minute); err == nil {
				t.Error("the proxy's key", n, sign)
			}
			if _, err := ProxyPublic(inPEM("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(k)))); err == nil {
				t.Error("a file with the proxy's key", n, sign)
			}
		}
	}
	// Why that matters: Go takes one signature for any text with such a key.
	one := make([]byte, 32)
	one[0] = 1
	if !ed25519.Verify(one, []byte("anything"), append(slices.Clone(one), make([]byte, 32)...)) {
		t.Error("Go refuses such a key by itself now")
	}
	for i := range 100 {
		if err := errors.Join(goodBroker(brokers(fmt.Sprint(i)).PublicKey()), goodProxy(public(proxys(fmt.Sprint(i))))); err != nil {
			t.Error("a good key:", err)
		}
	}
}

func TestBadKeys(t *testing.T) {
	p256 := must(ecdh.P256().GenerateKey(rand.Reader))
	mine, theirs := []*ecdh.PrivateKey{broker}, []ed25519.PublicKey{public(proxy)}
	for what, err := range map[string]error{
		"no broker's key":            second(NewSealer(nil, proxy)),
		"another curve":              second(NewSealer(p256.PublicKey(), proxy)),
		"no own key":                 second(NewSealer(broker.PublicKey(), nil)),
		"no key":                     second(NewOpener(nil, theirs, time.Minute)),
		"no proxy":                   second(NewOpener(mine, nil, time.Minute)),
		"a broker's of another kind": second(NewOpener([]*ecdh.PrivateKey{p256}, theirs, time.Minute)),
		"half a key":                 second(NewOpener(mine, []ed25519.PublicKey{public(proxy)[:16]}, time.Minute)),
		"the same key twice":         second(NewOpener(append(mine, broker), theirs, time.Minute)),
		"the same proxy twice":       second(NewOpener(mine, append(theirs, theirs[0]), time.Minute)),
		"no longest request":         second(NewOpener(mine, theirs, 0)),
		"a part of a second":         second(NewOpener(mine, theirs, 1500*time.Millisecond)),
	} {
		if err == nil {
			t.Error(what)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func inPEM(kind string, b []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}) }

func TestKeysFromFiles(t *testing.T) {
	private := func(k any) []byte { return inPEM("PRIVATE KEY", must(x509.MarshalPKCS8PrivateKey(k))) }
	shown := func(k any) []byte { return inPEM("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(k))) }
	other := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	files := map[string][]byte{"broker": private(broker), "broker's public": shown(broker.PublicKey()), "proxy": private(proxy), "proxy's public": shown(public(proxy)),
		"another kind": private(other), "another kind's public": shown(other.Public()), "nothing": nil, "raw": broker.Bytes(),
		"two": append(private(broker), private(broker)...), "half": inPEM("PRIVATE KEY", private(broker)[:20])}
	reads := map[string]func([]byte) (any, error){
		"broker":          func(b []byte) (any, error) { k, err := BrokerPrivate(b); return k, err },
		"broker's public": func(b []byte) (any, error) { k, err := BrokerPublic(b); return k, err },
		"proxy":           func(b []byte) (any, error) { k, err := ProxyPrivate(b); return k, err },
		"proxy's public":  func(b []byte) (any, error) { k, err := ProxyPublic(b); return k, err },
	}
	for kind, read := range reads {
		for name, file := range files {
			if _, err := read(file); (err == nil) != (kind == name) {
				t.Errorf("a file for %s that has %s: %v", kind, name, err)
			}
		}
	}
	if !must(BrokerPrivate(files["broker"])).Equal(broker) || !must(BrokerPublic(files["broker's public"])).Equal(broker.PublicKey()) ||
		!must(ProxyPrivate(files["proxy"])).Equal(proxy) || !must(ProxyPublic(files["proxy's public"])).Equal(public(proxy)) {
		t.Error("a key is another one after it was read")
	}
}

// The README and the design say to make the keys with OpenSSL.
func TestKeysOfOpenSSL(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("there's no openssl")
	}
	make := func(kind string) (private, public []byte) {
		file := filepath.Join(t.TempDir(), "key.pem")
		if out, err := exec.Command("openssl", "genpkey", "-algorithm", kind, "-out", file).CombinedOutput(); err != nil {
			t.Skipf("this openssl doesn't make them: %s", out)
		}
		public, err := exec.Command("openssl", "pkey", "-in", file, "-pubout").Output()
		if err != nil {
			t.Fatal(err)
		}
		return must(os.ReadFile(file)), public
	}
	b, bp := make("X25519")
	p, pp := make("ED25519")
	text := must(must(NewSealer(must(BrokerPublic(bp)), must(ProxyPrivate(p)))).Seal(request()))
	o := must(NewOpener([]*ecdh.PrivateKey{must(BrokerPrivate(b))}, []ed25519.PublicKey{must(ProxyPublic(pp))}, 5*time.Minute))
	if _, err := o.Open(text, caller, start); err != nil {
		t.Error(err)
	}
}

// A fixed id. If this fails, the format has changed, and a broker of an older version can't open what this proxy makes.
func TestTheFixedID(t *testing.T) {
	file := filepath.Join("..", "..", "tests", "fixtures", "request-id.json")
	type fixed struct {
		About  string `json:"about"`
		Broker string `json:"brokerKeyIsTheSHA256Of"`
		Proxy  string `json:"proxySeedIsTheSHA256Of"`
		Header string `json:"header"`
		Holds  ID     `json:"holds"`
	}
	if *writes {
		f := fixed{About: "Made up, for tests. src/requestid/ reads it.", Broker: "a made-up broker, for tests", Proxy: "a made-up proxy, for tests"}
		s := must(NewSealer(brokers(f.Broker).PublicKey(), proxys(f.Proxy)))
		f.Header = must(s.Seal(request()))
		f.Holds = *must(must(NewOpener([]*ecdh.PrivateKey{brokers(f.Broker)}, []ed25519.PublicKey{public(proxys(f.Proxy))}, 5*time.Minute)).Open(f.Header, caller, start))
		var b bytes.Buffer
		e := jsonv1.NewEncoder(&b)
		e.SetIndent("", "  ")
		if err := errors.Join(e.Encode(f), os.WriteFile(file, b.Bytes(), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	var f fixed
	if err := jsonv1.Unmarshal(must(os.ReadFile(file)), &f); err != nil {
		t.Fatal(err)
	}
	o := must(NewOpener([]*ecdh.PrivateKey{brokers(f.Broker)}, []ed25519.PublicKey{public(proxys(f.Proxy))}, 5*time.Minute))
	got, err := o.Open(f.Header, Caller{f.Holds.Sandbox, f.Holds.Org, f.Holds.Agent}, time.Unix(f.Holds.Issued, 0))
	if err != nil || *got != f.Holds {
		t.Errorf("%+v %v", got, err)
	}
}
