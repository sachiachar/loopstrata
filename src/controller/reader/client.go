package reader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
)

// largestAnswer is the most that the client reads of an answer. The trimmed copy has mostCopy bytes at most, which base64 makes a third larger.
const largestAnswer = 2 << 20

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

// Read is what the reader read: the operations found, and the trimmed copy of the document with only those. The controller checked it again.
type Read struct {
	Operations []string
	Document   []byte // JSON, which the reader wrote again
	Hash       string // the sha256 of Document, in hex
	Server     string // the one server of Document, which the reader checked
}

// Operations asks which of the operations the OpenAPI document at an address has, and gives those, with the trimmed copy. Each error is an
// *drivers.Error:
//   - HostNotAllowed, if the address, or a server in the document, is refused;
//   - UnsafeDocument, if no gateway can serve the document safely, and TooLarge if the copy doesn't fit in a ConfigMap;
//   - NoAnswer, if the document can't be read, or the reader gives no answer, or one that doesn't pass the controller's own check.
//     Its message never says what answered at the address.
func (c *Client) Operations(ctx context.Context, address, org string, operations []string) (Read, error) {
	none := Read{}
	a, err := c.ask(ctx, Path, address, org, operations)
	if err != nil {
		return none, err
	}
	shown := checks.Shown(address)
	switch {
	case a.Unread:
		return none, drivers.TryAgain("openapi %s: the document could not be read", shown)
	case a.Refused == "document":
		if e := documentRefused(a, shown, operations); e != nil {
			return none, e
		}
		return none, errAnswer
	case a.Refused != "":
		why, known := whys[a.Why]
		if !known || a.Refused != "address" && a.Refused != "server" {
			return none, errAnswer
		}
		if a.Refused == "server" {
			return none, &drivers.Error{Reason: "HostNotAllowed", Message: "openapi " + shown + ": a server that the document names " + why}
		}
		return none, &drivers.Error{Reason: "HostNotAllowed", Message: "openapi " + shown + " " + why}
	}
	if !onlyAsked(a.Found, operations) {
		return none, errAnswer
	}
	// Nothing here trusts the reader. An answer needs its copy, with its hash and its server, and the copy must be one that trim makes.
	sum := sha256.Sum256(a.Document)
	if a.Hash != hex.EncodeToString(sum[:]) || !recheck(ctx, a.Document, a.Server, org, a.Found) {
		return none, drivers.TryAgain("the reader's answer isn't used: its copy of the document doesn't pass the controller's own check")
	}
	return Read{Operations: a.Found, Document: a.Document, Hash: a.Hash, Server: a.Server}, nil
}

// documentRefused is the error for a document that the reader refused, or nil if the answer can't be read. The message names only an operation
// that the Tool named, and a header of the fixed list that a model may not set.
func documentRefused(a Answer, shown string, operations []string) error {
	asked := a.Operation != "" && slices.Contains(operations, a.Operation)
	unsafe := func(format string, args ...any) error {
		return &drivers.Error{Reason: "UnsafeDocument", Message: "openapi " + shown + ": " + fmt.Sprintf(format, args...)}
	}
	switch {
	case a.Why == "duplicate" && asked && a.Header == "":
		return unsafe("two operations have the operationId %s. A gateway couldn't tell which one was approved", a.Operation)
	case a.Why == "ref" && (a.Operation == "" || asked) && a.Header == "":
		where := "the document"
		if asked {
			where = "operation " + a.Operation
		}
		return unsafe("%s has a $ref that leads out of the document's components, to nothing, or into a loop. A $ref where a parameter goes must be to #/components/parameters/<name>", where)
	case a.Why == "header" && asked && a.Header == forwarded:
		return unsafe("operation %s has a header parameter that starts with x-forwarded-. A model could set it. Take it out of the document: the gateway sets such headers itself", a.Operation)
	case a.Why == "header" && asked && slices.Contains(forbidden, a.Header):
		return unsafe("operation %s has the header parameter %s. A model could set it. Take it out of the document: the gateway sets such headers itself", a.Operation, a.Header)
	case a.Operation != "" || a.Header != "":
		return nil
	case a.Why == "path":
		return unsafe("a path item is a $ref. The reader can't see which operations it has. Write the path item in the document itself")
	case a.Why == "hosts":
		return unsafe("the servers of the Tool's operations have more than one host, or more than one address with the variables' defaults. A gateway sends a Tool's calls to one server")
	case a.Why == "size":
		return &drivers.Error{Reason: "TooLarge", Message: fmt.Sprintf("openapi %s: the copy of the document with only the Tool's operations has more than %d KiB. That's the most that fits in a ConfigMap", shown, mostCopy>>10)}
	}
	return nil
}

// errAnswer is an answer of the reader that the controller doesn't take.
var errAnswer = drivers.TryAgain("the reader's answer can't be read")

// Tools asks which of these operations are tools of the MCP server at an address, and gives those. Each error is an *drivers.Error:
//   - HostNotAllowed, if the address is refused;
//   - UnsafeDocument, if the server offers two tools with the name of one of the operations;
//   - NoAnswer, if the server's list can't be read, such as when it wants a sign-in first, or if the reader gives no answer or one that can't
//     be right. Its message never says what answered at the address.
func (c *Client) Tools(ctx context.Context, address, org string, operations []string) ([]string, error) {
	a, err := c.ask(ctx, ToolsPath, address, org, operations)
	if err != nil {
		return nil, err
	}
	shown := checks.Shown(address)
	why, known := whys[a.Why]
	switch {
	case a.Unread:
		return nil, drivers.TryAgain("mcp %s: the server's list of tools could not be read", shown)
	case a.Refused == "address" && known:
		return nil, &drivers.Error{Reason: "HostNotAllowed", Message: "mcp " + shown + " " + why}
	case a.Refused == "tools" && a.Why == "duplicate" && slices.Contains(operations, a.Operation):
		return nil, &drivers.Error{Reason: "UnsafeDocument", Message: "mcp " + shown + ": the server offers two tools with the name " + a.Operation +
			". A gateway couldn't tell which one was approved"}
	case a.Refused != "" || !onlyAsked(a.Found, operations):
		return nil, errAnswer
	}
	return a.Found, nil
}

// onlyAsked is whether each operation found was asked for, and is there once.
func onlyAsked(found, asked []string) bool {
	for i, f := range found {
		if i >= len(asked) || !slices.Contains(asked, f) || slices.Contains(found[:i], f) {
			return false
		}
	}
	return true
}

// ask sends the reader one question. Each error is a NoAnswer.
func (c *Client) ask(ctx context.Context, path, address, org string, operations []string) (Answer, error) {
	none := Answer{}
	if c == nil || c.address == "" {
		return none, drivers.TryAgain("the controller has no reader. Set --reader")
	}
	body, err := json.Marshal(Question{Address: address, Org: org, Operations: operations})
	if err != nil {
		return none, err
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address+path, bytes.NewReader(body))
	if err != nil {
		return none, drivers.TryAgain("the reader's address can't be used")
	}
	q.Header.Set("Content-Type", "application/json")
	got, err := c.http.Do(q)
	if err != nil {
		return none, drivers.TryAgain("the reader gives no answer")
	}
	defer got.Body.Close()
	if got.StatusCode == http.StatusServiceUnavailable {
		return none, drivers.TryAgain("the reader is busy")
	}
	var a Answer
	if err := json.NewDecoder(io.LimitReader(got.Body, largestAnswer)).Decode(&a); got.StatusCode != http.StatusOK || err != nil {
		return none, errAnswer
	}
	return a, nil
}
