package substrate

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials"
)

const (
	// Its Service has no address of its own, so its name gives those of all replicas.
	address, serverName = "dns:///api.ate-system.svc:443", "api.ate-system.svc"

	// deployment.yaml puts these files there. The kubelet renews both while the program runs, so each connection reads them again.
	ownCertificate = "/run/substrate/credential-bundle.pem" // the key and the certificates, in one file
	authorities    = "/run/substrate/trust-bundle.pem"
)

// dial makes the connection. It opens nothing yet: the first call does, and one after a loss.
func dial() (*grpc.ClientConn, error) { return dialWith(address, ownCertificate, authorities) }

// dialWith is dial with other places, for the tests.
func dialWith(address, certificate, authorities string) (*grpc.ClientConn, error) {
	retry := backoff.DefaultConfig
	retry.MaxDelay = 10 * time.Second // and not 2 minutes: a loop tries again sooner than that
	return grpc.NewClient(address,
		grpc.WithTransportCredentials(credentials.NewTLS(secure(certificate, authorities))),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: retry, MinConnectTimeout: longestCall}),
		grpc.WithDefaultServiceConfig(`{"loadBalancingConfig": [{"round_robin": {}}]}`),
		grpc.WithDisableServiceConfig(), // DNS decides nothing but addresses
		grpc.WithNoProxy())
}

// secure is TLS with the controller's certificate, and a server that must prove its name to Substrate's own authorities.
func secure(certificate, authorities string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: serverName,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			c, err := tls.LoadX509KeyPair(certificate, certificate)
			return &c, err
		},
		// Go would read the authorities once. So its check is off, and VerifyConnection does the same check with the file as it is now.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			pem, err := os.ReadFile(authorities)
			if err != nil {
				return err
			}
			roots, between := x509.NewCertPool(), x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) {
				return errors.New("no certificate in " + authorities)
			}
			if len(s.PeerCertificates) == 0 {
				return errors.New("the server shows no certificate")
			}
			for _, c := range s.PeerCertificates[1:] {
				between.AddCert(c)
			}
			_, err = s.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: between, DNSName: serverName})
			return err
		},
	}
}
