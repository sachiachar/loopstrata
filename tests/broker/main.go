// A test broker: it finds out whether the design in docs/IDENTITY-BROKER.md works on a real Substrate, before the real one is written.
// It forwards and nothing more: no token exchange, no Holds, no audit. Don't run it for real agents. README.md says how to use it.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	commands := map[string]func([]string) error{"keys": keys, "seal": seal, "broker": serveBroker, "upstream": serveUpstream, "agent": serveAgent, "through": through}
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: broker keys|seal|broker|upstream|agent|through [flags]. -h after a command shows its flags")
		os.Exit(2)
	}
	if err := commands[os.Args[1]](os.Args[2:]); err != nil {
		log.Fatal(err)
	}
}

func keys(args []string) error {
	f := flag.NewFlagSet("keys", flag.ExitOnError)
	private, public := f.String("private", "broker.key", "where to write the broker's private key"), f.String("public", "broker.pub", "where to write its public key")
	f.Parse(args)
	return writeKeys(*private, *public)
}

func seal(args []string) error {
	f := flag.NewFlagSet("seal", flag.ExitOnError)
	public := f.String("public", "broker.pub", "the broker's public key")
	sandbox, user := f.String("sandbox", "", "for which sandbox: <atespace>/<name>"), f.String("user", "test-user", "a made-up user. Never a real token: the test agent prints none, but this isn't built to keep secrets")
	ttl := f.Duration("ttl", time.Hour, "how long it's valid; negative for one that has expired")
	f.Parse(args)
	if *sandbox == "" {
		return fmt.Errorf("-sandbox is needed")
	}
	key, err := readPublic(*public)
	if err != nil {
		return err
	}
	id, err := sealID(key, requestID{Sandbox: *sandbox, User: *user, Expires: time.Now().Add(*ttl).Unix()})
	if err == nil {
		fmt.Println(id)
	}
	return err
}

func serveBroker(args []string) error {
	f := flag.NewFlagSet("broker", flag.ExitOnError)
	listen := f.String("listen", ":8443", "where to listen")
	cert, key := f.String("tls-cert", "", "its certificate; plain http without one"), f.String("tls-key", "", "the certificate's key")
	issuer, ca := f.String("issuer", "https://idp.ate-system.svc", "Substrate's issuer of sandboxes' tokens"), f.String("issuer-ca", "", "the authorities that signed the issuer's certificate; the system's if none")
	audience := f.String("audience", "loopstrata-broker", "the audience that the egress policy asks for")
	private := f.String("private", "broker.key", "the private key that opens ids")
	model, mcp := f.String("model", "", "where /model goes"), f.String("mcp", "", "where /mcp goes")
	gatewayToken := f.String("gateway-token-file", "", "a file with one token for the gateways, the same for every call. Only for the test through real gateways")
	replica := f.String("replica", os.Getenv("HOSTNAME"), "this replica's name, shown in each answer")
	f.Parse(args)

	trust, err := clientWith(*ca)
	if err != nil {
		return err
	}
	opens, err := readPrivate(*private)
	if err != nil {
		return err
	}
	b := &broker{proofs: &verifier{issuer: *issuer, audience: *audience, client: trust}, key: opens, replica: *replica, to: map[string]*url.URL{}}
	for path, address := range map[string]string{"model": *model, "mcp": *mcp} {
		if b.to[path], err = url.Parse(address); err != nil || b.to[path].Host == "" {
			return fmt.Errorf("-%s needs an address: %q", path, address)
		}
	}
	if *gatewayToken != "" {
		token, err := os.ReadFile(*gatewayToken)
		if err != nil {
			return err
		}
		b.gatewayToken = string(trimSpace(token))
	}
	log.Printf("broker %s on %s, for tokens of %s", *replica, *listen, *issuer)
	return serve(*listen, b.handler(), *cert, *key)
}

// serve has no limit on how long an answer may take: that's one of the things to test.
func serve(address string, h http.Handler, cert, key string) error {
	s := &http.Server{Addr: address, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	if cert != "" {
		return s.ListenAndServeTLS(cert, key)
	}
	// HTTP/2 without TLS too, since the egress gateway may speak it.
	s.Protocols = new(http.Protocols)
	s.Protocols.SetHTTP1(true)
	s.Protocols.SetUnencryptedHTTP2(true)
	return s.ListenAndServe()
}

func clientWith(caFile string) (*http.Client, error) {
	c := &http.Client{Timeout: 10 * time.Second}
	if caFile == "" {
		return c, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s has no certificate", caFile)
	}
	c.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	return c, nil
}
