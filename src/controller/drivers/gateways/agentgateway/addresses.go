package agentgateway

import (
	"net/url"
	"strings"

	"loopstrata.org/controller/drivers"
)

var _ drivers.Addresses = (*Driver)(nil)

// endpoints is the path of each format's one endpoint, at the model service and below a Model's address here.
var endpoints = map[string]string{"openai-chat": "/v1/chat/completions", "anthropic-messages": "/v1/messages"}

// modelPath is where a Model is for an Org.
func modelPath(org, model string) string { return "/models/" + org + "/" + model }

// ModelAt is a Model's address for an Org, with the endpoint of the Model's format. An agent leaves out v1/, or doesn't: the broker takes both.
func (*Driver) ModelAt(p drivers.Provider, org string, m drivers.Model) (call, at string, err error) {
	endpoint, ok := endpoints[m.API]
	if !ok || !plain(m.Name) {
		return "", "", &drivers.Error{Reason: "NotSupported", Message: "agentgateway's driver serves no Model of this name or format"}
	}
	at, err = addressAt(p, org, modelPath(org, m.Name)+endpoint)
	return strings.TrimPrefix(endpoint, "/v1/"), at, err
}

// ToolsAt is the one address of an Org's Tools.
func (*Driver) ToolsAt(p drivers.Provider, org string) (string, error) {
	return addressAt(p, org, toolsPath(org))
}

// addressAt is a path at the provider's `url`. That has no path of its own: the routes hold at the Gateway's root.
func addressAt(p drivers.Provider, org, path string) (string, error) {
	gw, err := url.Parse(p.URL)
	if err != nil || gw.Host == "" || gw.User != nil || gw.RawQuery != "" || gw.Fragment != "" || strings.Trim(gw.Path, "/") != "" || !plain(org) {
		return "", &drivers.Error{Reason: "UrlMissing", Message: "provider " + p.Name + " needs a url with a host and no path: agents reach the gateway there"}
	}
	return gw.Scheme + "://" + gw.Host + path, nil
}
