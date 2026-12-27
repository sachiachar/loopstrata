// Package proxies asks each replica of agent-proxy where it sends the agents' requests. docs/AGENT-PROXY.md#the-address-for-the-controller.
package proxies

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// Namespace and account are whose pods are asked, and nobody else's. policies/agent-proxy-rights.yaml makes both.
	Namespace, account = "loopstrata-proxy", "agent-proxy"
	port               = "8444"
	identity           = "spiffe://cluster.local/ns/" + Namespace + "/sa/" + account

	// deployment.yaml puts these files there. The kubelet renews both, so each call reads them again.
	authorities = "/run/agent-proxy/trust-bundle.pem"
	token       = "/run/agent-proxy/token" // of the controller's service account, for the audience agent-proxy

	longestCall = 5 * time.Second
	mostAnswer  = 16 << 20
)

// State is what one replica says.
type State struct {
	Replica    string  `json:"replica"`
	Age        int64   `json:"age"`
	RefusesAll bool    `json:"refusesAll"` // then Agents is empty, and says nothing
	Agents     []Agent `json:"agents"`
}

// Agent is where the new requests to one agent go.
type Agent struct {
	UID       types.UID `json:"uid"`
	Template  string    `json:"template"`
	Sandboxes []Sandbox `json:"sandboxes"`
}

// Sandbox is one that gets requests.
type Sandbox struct {
	Name string `json:"name"`
	// FailingFor is since how many seconds it doesn't answer /healthz. It's 0 until it failed three times.
	FailingFor int64 `json:"failingFor"`
}

// Sends says whether an agent's new requests can go to this sandbox. One that doesn't answer still counts: it gets them again once it does.
func (a Agent) Sends(name string) bool {
	return slices.ContainsFunc(a.Sandboxes, func(s Sandbox) bool { return s.Name == name })
}

// Serves is where this replica sends an agent's new requests. It has no template for none, and `known` is false if its view is old.
func (s State) Serves(agent types.UID) (to Agent, known bool) {
	for _, a := range s.Agents {
		if a.UID == agent {
			return a, !s.RefusesAll
		}
	}
	return Agent{}, !s.RefusesAll
}

// Client asks them.
type Client struct {
	kube               client.Reader // reads live, and not from a copy in memory
	authorities, token string
	port               string
}

// New is for the proxies in this cluster.
func New(kube client.Reader) *Client { return &Client{kube, authorities, token, port} }

// Ask gives every replica's answer. If one doesn't answer, it's an error, whose text may go in a status. A pod that ends is asked too: it can
// still have requests. One without an address yet has sent none.
func (c *Client) Ask(ctx context.Context) ([]State, error) {
	pods := &corev1.PodList{}
	if err := c.kube.List(ctx, pods, client.InNamespace(Namespace)); err != nil {
		return nil, errors.New("the controller can't list agent-proxy's pods: install policies/agent-proxy-rights.yaml")
	}
	var asked []corev1.Pod
	for _, p := range pods.Items {
		if p.Spec.ServiceAccountName == account && p.Status.PodIP != "" && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
			asked = append(asked, p)
		}
	}
	states, wrong := make([]State, len(asked)), make([]error, len(asked))
	var all sync.WaitGroup
	for n, p := range asked {
		all.Go(func() {
			if states[n], wrong[n] = c.one(ctx, p.Status.PodIP); wrong[n] != nil {
				wrong[n] = fmt.Errorf("%s: %w", p.Name, wrong[n])
			}
		})
	}
	all.Wait()
	return states, errors.Join(wrong...)
}

func (c *Client) one(ctx context.Context, ip string) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	own, err := os.ReadFile(c.token)
	if err != nil {
		return State{}, errors.New("the controller has no token for it")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+net.JoinHostPort(ip, c.port)+"/state", nil)
	if err != nil {
		return State{}, errors.New("its address can't be used")
	}
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(own)))
	// A connection for each call: the certificates are short-lived, and a pod's address can become another's.
	to := &http.Transport{TLSClientConfig: c.secure(), DisableKeepAlives: true}
	defer to.CloseIdleConnections()
	answer, err := (&http.Client{Transport: to, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		return State{}, errors.New("it gives no answer, or doesn't prove who it is")
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return State{}, fmt.Errorf("it refuses the controller, with the status %d", answer.StatusCode)
	}
	var s State
	if json.NewDecoder(io.LimitReader(answer.Body, mostAnswer)).Decode(&s) != nil || s.Replica == "" {
		return State{}, errors.New("its answer can't be read")
	}
	return s, nil
}

// secure is TLS with a server that must be agent-proxy. The check comes before anything is sent, the token above all.
func (c *Client) secure() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Go would check the name in the address, and a pod's certificate has none. VerifyConnection does the whole check instead.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			pem, err := os.ReadFile(c.authorities)
			if err != nil {
				return err
			}
			roots, between := x509.NewCertPool(), x509.NewCertPool()
			if !roots.AppendCertsFromPEM(pem) || len(s.PeerCertificates) == 0 {
				return errors.New("no certificate")
			}
			for _, one := range s.PeerCertificates[1:] {
				between.AddCert(one)
			}
			own := s.PeerCertificates[0]
			if _, err := own.Verify(x509.VerifyOptions{Roots: roots, Intermediates: between, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
				return err
			}
			if len(own.URIs) != 1 || own.URIs[0].String() != identity {
				return errors.New("it isn't agent-proxy")
			}
			return nil
		},
	}
}
