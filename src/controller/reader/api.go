package reader

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"loopstrata.org/controller/drivers"
)

// APIOf reads from a trimmed copy where each call goes. It's only for a copy that the controller checked and kept: see recheck.
func APIOf(ctx context.Context, trimmed []byte) (drivers.API, error) {
	var d document
	if err := json.Unmarshal(trimmed, &d); err != nil {
		return drivers.API{}, err
	}
	if len(d.Servers) != 1 || d.Servers[0].URL == "" {
		return drivers.API{}, errors.New("it isn't a trimmed copy: it needs one server")
	}
	at, err := url.Parse(d.Servers[0].URL)
	if err != nil {
		return drivers.API{}, err
	}
	s, _, err := parseJSON(ctx, trimmed, at)
	if err != nil {
		return drivers.API{}, err
	}
	out := drivers.API{Server: d.Servers[0].URL, Calls: map[string]drivers.Call{}}
	for _, it := range s.items {
		for _, o := range it.ops {
			if _, twice := out.Calls[o.id]; twice || o.id == "" {
				return drivers.API{}, errors.New("it isn't a trimmed copy: each operation needs an operationId of its own")
			}
			out.Calls[o.id] = drivers.Call{Method: strings.ToUpper(o.method), Path: it.path}
		}
	}
	return out, nil
}
