package reader

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// API is what a trimmed copy says that its operations do: where each call goes.
type API struct {
	Server string          // the address of the one server
	Calls  map[string]Call // by operationId
}

// Call is what an operation asks of the server.
type Call struct {
	Method string // such as GET
	Path   string // as the document has it, below the server's own path
}

// APIOf reads it from a trimmed copy. It's only for a copy that the controller checked and kept: see recheck.
func APIOf(ctx context.Context, trimmed []byte) (API, error) {
	var d document
	if err := json.Unmarshal(trimmed, &d); err != nil {
		return API{}, err
	}
	if len(d.Servers) != 1 || d.Servers[0].URL == "" {
		return API{}, errors.New("it isn't a trimmed copy: it needs one server")
	}
	at, err := url.Parse(d.Servers[0].URL)
	if err != nil {
		return API{}, err
	}
	s, _, err := parseJSON(ctx, trimmed, at)
	if err != nil {
		return API{}, err
	}
	out := API{Server: d.Servers[0].URL, Calls: map[string]Call{}}
	for _, it := range s.items {
		for _, o := range it.ops {
			if _, twice := out.Calls[o.id]; twice || o.id == "" {
				return API{}, errors.New("it isn't a trimmed copy: each operation needs an operationId of its own")
			}
			out.Calls[o.id] = Call{Method: strings.ToUpper(o.method), Path: it.path}
		}
	}
	return out, nil
}
