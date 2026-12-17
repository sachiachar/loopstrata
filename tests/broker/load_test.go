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
	"regexp"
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
	if !lostNone(report.String(), "two") || lostNone(report.String(), "one") {
		t.Error("the stopped replica, and only that one, has to lose its streams")
	}
}

// lostNone: the report says that all of the replica's streams came to their end.
func lostNone(report, replica string) bool {
	found := regexp.MustCompile(` ` + replica + `: (\d+) of (\d+) streams`).FindStringSubmatch(report)
	return found != nil && found[1] == found[2]
}

// A run in which no replica stops proves nothing about losing one.
func TestLoadFailsIfNoReplicaIsStopped(t *testing.T) {
	var next atomic.Int64
	report := loadReport(t, "streams=4&calls=1&watch=100ms&hold=300ms&most=1s", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tool" {
			w.Header().Set("X-Broker-Replica", strconv.FormatInt(next.Add(1)%2, 10))
			io.WriteString(w, "first\n")
			http.NewResponseController(w).Flush()
			time.Sleep(200 * time.Millisecond)
			io.WriteString(w, "last\n")
		}
	})
	if !strings.Contains(report, "only its streams were lost: saw 0 of 2 replicas lost streams") || !strings.Contains(report, "\nFAILED: 1 of 5") {
		t.Errorf("nobody lost a stream, and the report is\n%s", report)
	}
}

// An answer can stop after its headers. That call has failed too.
func TestACallThatHangsAfterItsHeadersHasFailed(t *testing.T) {
	report := loadReport(t, "streams=0&calls=2&watch=0s&hold=100ms&limit=100ms", func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).Flush()
		if r.URL.Path == "/model/short" {
			<-r.Context().Done()
		}
	})
	if !strings.Contains(report, "FAIL  2 short calls each way: saw 2 that failed") {
		t.Errorf("the calls never ended, and the report is\n%s", report)
	}
}

// The broker can also hang before a stream's first event, with or without its headers.
func TestStreamsThatNeverOpenAreReported(t *testing.T) {
	for _, headers := range []bool{false, true} {
		report := loadReport(t, "streams=3&calls=0&watch=0s&hold=100ms&open=200ms", func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if headers {
				http.NewResponseController(w).Flush()
			}
			<-r.Context().Done()
		})
		if !strings.Contains(report, "saw 3 that didn't: didn't open in 200ms") {
			t.Errorf("with headers: %v, the report is\n%s", headers, report)
		}
	}
}

// loadReport runs the load test against a broker that does what the handler says.
func loadReport(t *testing.T, query string, broker http.HandlerFunc) string {
	b := httptest.NewServer(broker)
	defer b.Close()
	a := httptest.NewServer(newAgent(b.URL, b.URL+"/direct").handler())
	defer a.Close()
	client := &http.Client{Timeout: 30 * time.Second}
	got, err := client.Get(a.URL + "/load?" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	report, err := io.ReadAll(got.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(report)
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

// A replica that dies suddenly can leave calls and streams that never answer and never fail. The test must say so, and end.
func TestLoadEndsWhenTheBrokerHangs(t *testing.T) {
	var calls atomic.Int64
	report := loadReport(t, "streams=3&calls=1&watch=1s&hold=1s&grace=500ms&limit=200ms&most=1s", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tool" {
			w.Header().Set("X-Broker-Replica", "dead")
			io.WriteString(w, "first\n")
			http.NewResponseController(w).Flush()
			<-r.Context().Done()
		} else if calls.Add(1) == 4 {
			<-r.Context().Done()
		}
	})
	for _, want := range []string{"1 of them because nothing came in 200ms", "PASS  new calls go on", "dead: 0 of 3 streams came to their end, 3 hung without an error",
		"saw 1 of 1 replicas lost streams"} {
		if !strings.Contains(report, want) {
			t.Errorf("no %q in\n%s", want, report)
		}
	}
}
