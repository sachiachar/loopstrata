package reader

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
)

// Client is how the controller asks the reader. It sends the reader no credential.
type Client struct {
	address string
	http    *http.Client
}

// NewClient is a client of the reader at this address, such as http://reader.loopstrata-system.svc:8080. Empty for none: then each question
// gets NoAnswer.
func NewClient(address string) *Client {
	return &Client{address: address, http: &http.Client{
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true}, // no proxy: the reader is in the cluster
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       longest + 5*time.Second,
	}}
}

// What a refusal's `why` means, for people.
var whys = map[string]string{
	"name":    "isn't a name that the platform opens",
	"private": "leads to an address inside the cluster or in a private network",
	"alias":   "is a Service that's an alias (ExternalName) of another name",
}

// Operations asks which of the operations the OpenAPI document at an address has, and gives those. Each error is an *drivers.Error:
//   - HostNotAllowed, if the address, or a server in the document, is refused;
//   - NoAnswer, if the document can't be read, or the reader gives no answer. Its message never says what answered at the address.
func (c *Client) Operations(ctx context.Context, address, org string, operations []string) ([]string, error) {
	if c == nil || c.address == "" {
		return nil, drivers.TryAgain("the controller has no reader. Set --reader")
	}
	body, err := json.Marshal(Question{Address: address, Org: org, Operations: operations})
	if err != nil {
		return nil, err
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address+Path, bytes.NewReader(body))
	if err != nil {
		return nil, drivers.TryAgain("the reader's address can't be used")
	}
	q.Header.Set("Content-Type", "application/json")
	got, err := c.http.Do(q)
	if err != nil {
		return nil, drivers.TryAgain("the reader gives no answer")
	}
	defer got.Body.Close()
	if got.StatusCode == http.StatusServiceUnavailable {
		return nil, drivers.TryAgain("the reader is busy")
	}
	var a Answer
	if err := json.NewDecoder(io.LimitReader(got.Body, 1<<20)).Decode(&a); got.StatusCode != http.StatusOK || err != nil {
		return nil, drivers.TryAgain("the reader's answer can't be read")
	}
	shown := checks.Shown(address)
	switch {
	case a.Unread:
		return nil, drivers.TryAgain("openapi %s: the document could not be read", shown)
	case a.Refused != "":
		why, known := whys[a.Why]
		if !known || a.Refused != "address" && a.Refused != "server" {
			return nil, drivers.TryAgain("the reader's answer can't be read")
		}
		if a.Refused == "server" {
			return nil, &drivers.Error{Reason: "HostNotAllowed", Message: "openapi " + shown + ": a server that the document names " + why}
		}
		return nil, &drivers.Error{Reason: "HostNotAllowed", Message: "openapi " + shown + " " + why}
	}
	for _, f := range a.Found { // only what was asked: the reader repeats nothing of the document
		if !slices.Contains(operations, f) {
			return nil, drivers.TryAgain("the reader's answer can't be read")
		}
	}
	return a.Found, nil
}
