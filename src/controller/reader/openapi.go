package reader

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"sigs.k8s.io/yaml"
)

// document is what the reader needs of an OpenAPI document: the servers, and the operations' ids. Nothing else in it is read, and no reference
// ($ref) is followed: an operation that only a reference has isn't found.
type document struct {
	OpenAPI string                                `json:"openapi"`
	Servers []server                              `json:"servers"`
	Paths   map[string]map[string]json.RawMessage `json:"paths"`
}

type server struct {
	URL       string `json:"url"`
	Variables map[string]struct {
		Default string   `json:"default"`
		Enum    []string `json:"enum"`
	} `json:"variables"`
}

type operation struct {
	OperationID string   `json:"operationId"`
	Servers     []server `json:"servers"`
}

// methods are the fields of a path item that are operations.
var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// mostServers is the most addresses of servers that one document may have. Each is looked up, within the reader's 10 seconds.
const mostServers = 64

// errTooMany is a document with more than mostServers addresses of servers, with each value of their variables.
var errTooMany = errors.New("too many servers")

// parse reads an OpenAPI document of version 3, in JSON or YAML. It gives the ids of its operations, and the address of each server that it names,
// relative to `at`, with every value that a variable may take. It stops when ctx ends: an Org's document mustn't keep one of the reader's slots.
//
// A server whose address can't be read, or names a variable that the server doesn't define, is a refusal of the server's name, and not a
// document that couldn't be read: the document was read, and reading it again changes nothing.
func parse(ctx context.Context, b []byte, at *url.URL) (ids map[string]bool, servers []string, err error) {
	asJSON, err := yaml.YAMLToJSON(b) // JSON is YAML too
	if err != nil {
		return nil, nil, err
	}
	var d document
	if err := json.Unmarshal(asJSON, &d); err != nil {
		return nil, nil, err
	}
	if !strings.HasPrefix(d.OpenAPI, "3.") {
		return nil, nil, errors.New("not OpenAPI 3")
	}
	all := d.Servers
	ids = map[string]bool{}
	for _, item := range d.Paths {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		var s struct {
			Servers []server `json:"servers"`
		}
		if raw, ok := item["servers"]; ok {
			if err := json.Unmarshal(raw, &s.Servers); err != nil {
				return nil, nil, err
			}
		}
		all = append(all, s.Servers...)
		for _, m := range methods {
			raw, ok := item[m]
			if !ok {
				continue
			}
			var o operation
			if err := json.Unmarshal(raw, &o); err != nil {
				return nil, nil, err
			}
			if o.OperationID != "" {
				ids[o.OperationID] = true
			}
			all = append(all, o.Servers...)
		}
	}
	seen := map[string]bool{}
	for _, s := range all {
		addresses, err := s.addresses(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, address := range addresses {
			u, err := url.Parse(address)
			if err != nil || strings.ContainsAny(address, "{}") {
				return nil, nil, refusal{"server", "name"}
			}
			if address = at.ResolveReference(u).String(); !seen[address] {
				seen[address] = true
				servers = append(servers, address)
			}
		}
		if len(servers) > mostServers {
			return nil, nil, errTooMany
		}
	}
	return ids, servers, nil
}

// addresses is a server's address with each value of its variables: the default and those of `enum`. It stops as soon as there are more than
// mostServers, before it makes them.
func (s server) addresses(ctx context.Context) ([]string, error) {
	out := []string{s.URL}
	for name, v := range s.Variables {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(v.Enum) > mostServers {
			return nil, errTooMany
		}
		values := append([]string{v.Default}, v.Enum...)
		var next []string
		seen := map[string]bool{}
		for _, address := range out {
			for _, value := range values {
				if with := strings.ReplaceAll(address, "{"+name+"}", value); !seen[with] {
					if len(next) == mostServers {
						return nil, errTooMany
					}
					seen[with] = true
					next = append(next, with)
				}
			}
		}
		out = next
	}
	return out, nil
}
