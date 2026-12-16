package main

import (
	"bufio"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestOneOfTwoReplicasIsStopped runs two brokers as programs of their own, behind a balancer that works like a Kubernetes Service: for each
// connection. LOAD=2000 go test -run OneOfTwo -v . runs it with as many streams as the design asks for, and shows the agent's report.
// What it measures is this computer, and never Substrate.
func TestOneOfTwoReplicasIsStopped(t *testing.T) {
	streams, _ := strconv.Atoi(os.Getenv("LOAD"))
	if streams == 0 {
		streams = 100
	}
	w, dir := newWorld(t), t.TempDir()
	program := filepath.Join(dir, "broker")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	private, public, ca := filepath.Join(dir, "key"), filepath.Join(dir, "pub"), filepath.Join(dir, "ca.pem")
	if err := writeKeys(private, public); err != nil {
		t.Fatal(err)
	}
	w.public, _ = readPublic(public)
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: w.issuer.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	var brokers []*exec.Cmd
	var addresses []string
	for _, name := range []string{"one", "two"} {
		free, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := free.Addr().String()
		free.Close()
		p := exec.Command(program, "broker", "-listen="+address, "-issuer="+w.issuer.URL, "-issuer-ca="+ca, "-private="+private, "-model="+w.upstream, "-mcp="+w.upstream, "-replica="+name)
		p.Stderr = os.Stderr
		if err := p.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Process.Kill(); p.Wait() })
		brokers, addresses = append(brokers, p), append(addresses, address)
		for range 100 {
			if got, err := http.Get("http://" + address + "/healthz"); err == nil {
				got.Body.Close()
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	a := httptest.NewServer(newAgent(w.egress(t, "acme/one", balancer(t, addresses)), w.egress(t, "acme/one", w.upstream)).handler())
	defer a.Close()
	q := url.Values{"id": {w.id(t, "acme/one", time.Hour)}, "streams": {strconv.Itoa(streams)}, "calls": {"200"}, "watch": {"3s"}, "hold": {"6s"}, "most": {"100ms"}}
	if os.Getenv("LOAD") != "" {
		q.Set("watch", "10s")
		q.Set("hold", "20s")
		q.Set("most", "10ms")
	}
	got, err := http.Get(a.URL + "/load?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	var report strings.Builder
	for lines := bufio.NewScanner(got.Body); lines.Scan(); {
		report.WriteString(lines.Text() + "\n")
		if strings.HasPrefix(lines.Text(), "Now stop one") {
			brokers[0].Process.Kill()
		}
	}
	t.Log("\n" + report.String())
	if !strings.Contains(report.String(), "\nPASSED") || !strings.Contains(report.String(), "at 2 replicas") {
		t.Error("the load test failed")
	}
}

// balancer sends each new connection to the next address that answers.
func balancer(t *testing.T, to []string) string {
	in, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close() })
	var next atomic.Int64
	go func() {
		for {
			from, err := in.Accept()
			if err != nil {
				return
			}
			go func() {
				defer from.Close()
				for range to {
					out, err := net.Dial("tcp", to[int(next.Add(1))%len(to)])
					if err != nil {
						continue
					}
					defer out.Close()
					go func() { io.Copy(out, from); out.Close() }()
					io.Copy(from, out)
					return
				}
			}()
		}
	}()
	return "http://" + in.Addr().String()
}
