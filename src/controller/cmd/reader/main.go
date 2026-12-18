// The reader. It opens what an Org's team points to, for the controller, and has no rights and no credentials. deployment.yaml runs it without a
// service account token, and with a NetworkPolicy. docs/CONTROLLER.md#reading-what-an-org-points-to has the design.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"loopstrata.org/controller/reader"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	var address, refuse, resolvConf string
	flag.StringVar(&address, "address", ":8080", "where the controller asks it")
	flag.StringVar(&refuse, "also-refuse", "", "required: more ranges that a public name may not lead to, with commas between them: the cluster's own, where they aren't private, the nodes' public addresses and the API server's public address. \"none\" if there are none")
	flag.StringVar(&resolvConf, "resolv-conf", "/etc/resolv.conf", "the file with the reader's name servers. Its search list isn't used")
	flag.Parse()
	if err := run(log, address, refuse, resolvConf); err != nil {
		log.Error("the reader stops", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, address, refuse, resolvConf string) error {
	ranges, err := parseRanges(refuse)
	if err != nil {
		return err
	}
	servers, err := reader.Nameservers(resolvConf)
	if err != nil {
		return err
	}
	s := &http.Server{
		Addr:              address,
		Handler:           reader.New(servers, ranges).Handler(log),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	log.Info("the reader starts", "address", address)
	return s.ListenAndServe()
}

// parseRanges reads ranges such as 192.0.2.10/32,2001:db8::/32, or "none". Nothing is an error: a cluster whose API server or nodes have public
// addresses must name them, so the reader doesn't start until somebody says which there are.
func parseRanges(s string) ([]netip.Prefix, error) {
	if strings.TrimSpace(s) == "none" {
		return nil, nil
	}
	if strings.TrimSpace(strings.ReplaceAll(s, ",", "")) == "" {
		return nil, errors.New("--also-refuse is required: give the public ranges of the API server and the nodes, or \"none\"")
	}
	var out []netip.Prefix
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("--also-refuse: %w", err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
