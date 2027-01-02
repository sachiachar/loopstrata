package agentgateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
)

// A Tool with an openapi backend gets a small gateway of its own: agentgateway 1.8.1 in standalone mode, which reads an OpenAPI document from a
// file. Its Kubernetes kinds can't. The first gateway, which agents call, makes every check that it makes for each Tool, and sends the calls that
// pass to the small one. This file makes the small gateway's objects. They need the provider's setting `openapi`.
//
// Its objects have a name made of all that's in them. So a new document gets a new small gateway, and never changes one that runs: agentgateway
// keeps the old document when it can't load a new one, and would go on with calls that nobody approves any more.

const (
	// The ports of a small gateway. Only the first gateway reaches callsPort and hashPort. The node asks readyPort. The
	// ports for administration and statistics are off: by default, any pod can read the statistics.
	callsPort = 3000
	hashPort  = 3001
	readyPort = 15021

	// smallNamespaceLabel is on the namespace of the small gateways. The admission policies in policies/controller-openapi.yaml hold where it is.
	smallNamespaceLabel = "loopstrata.org/small-gateways"
	// smallLabel is on each object of a small gateway, with its name, and toolLabel with the Tool's uid.
	smallLabel = "loopstrata.org/small-gateway"
	toolLabel  = "loopstrata.org/tool"
	// callsAnnotation is on a small gateway's Deployment: a hash of each call that it makes, with its server, method and path.
	callsAnnotation = "loopstrata.org/calls"
	// toolAnnotation is there too: the Tool, as `<org>/<tool>`. Live names it so.
	toolAnnotation = "loopstrata.org/tool"

	smallFiles = "/etc/gateway" // where its two files are, in its container

	// mostFiles is the most bytes of the two files. A ConfigMap holds 1 MiB, with its names and labels.
	mostFiles = 1<<20 - 16<<10
)

// smallPath is where a small gateway answers with its name, at hashPort. The first gateway has a route with the same path that leads there.
func smallPath(name string) string { return "/.loopstrata/small/" + name }

// passed is every header of a call that the small gateway keeps. All others go before the call reaches the API, such as a cookie. The MCP
// protocol of 2026-07-28 needs mcp-method and mcp-name. The API gets the user's token: it acts as the user.
var passed = []string{"accept", "authorization", "content-type", "mcp-method", "mcp-name", "mcp-protocol-version", "mcp-session-id"}

// pinned is an image with its digest.
var pinned = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9._:/-]*@sha256:[0-9a-f]{64}$`).MatchString

// smallSettings is what an operator sets for the small gateways. Each part is in their names, so a change of one makes all of them again.
type smallSettings struct {
	namespace string // their own, without Secrets
	image     string // agentgateway's, with its digest: the first gateway's version
	// Who may reach them: the first gateway's pods, by the name of its Gateway.
	gatewayNamespace, gateway string
	controllerNamespace       string // never theirs
}

// small is a Tool's small gateway.
type small struct {
	name    string // of each of its objects, and what it answers at smallPath
	objects []map[string]any
	host    string // where the first gateway reaches it
	calls   target // where the first gateway sends the Tool's calls
}

// cannot is the error for a Tool that this driver can't serve.
func cannot(format string, args ...any) *drivers.Error {
	return &drivers.Error{Reason: "NotSupported", Message: fmt.Sprintf(format, args...)}
}

// smallGateway makes the small gateway of a Tool, from its document as the controller checked it. The same input gives the same bytes. The error
// says why this driver can't serve the Tool. It never has text of the document.
func smallGateway(s smallSettings, provider string, org drivers.Org, t drivers.Tool, document []byte) (small, error) {
	none := small{}
	if !plain(s.namespace) || !pinned(s.image) {
		return none, cannot("the provider sets no namespace for openapi Tools, or no image with its digest")
	}
	if t.API == nil || len(document) == 0 {
		return none, cannot("the Tool has no document")
	}
	if sum := sha256.Sum256(document); hex.EncodeToString(sum[:]) != t.API.Hash {
		return none, cannot("the document isn't the one that was approved")
	}
	// 1. Where is the API?
	u, err := apiAt(t.API.Server, org)
	if err != nil {
		return none, err
	}
	// 2. Which of its operations may be called, and with what?
	approved := map[string]drivers.Call{}
	for _, at := range t.Operations {
		call, ok := t.API.Calls[at]
		if _, safe := quoted(at); !ok || !safe {
			return none, cannot("an operation has no approved call, or its name has a character that the driver doesn't put in a rule")
		}
		approved[at] = call
	}
	served, arguments, err := onlyApproved(document, approved)
	if err != nil {
		return none, err
	}

	// 3. Its configuration has its name in it, and its name is made of its configuration. So that's written twice: first without the name.
	host := strings.ToLower(u.Hostname())
	config := func(name string) ([]byte, error) { return smallConfig(name, host, port(u), u.Path, arguments) }
	unnamed, err := config("")
	if err != nil {
		return none, err
	}
	// agentgateway replaces `$NAME` in this file by a variable of its environment. The names in it came from the document.
	if bytes.Contains(unnamed, []byte("$")) {
		return none, cannot("the name of an operation or of a parameter has a $")
	}
	sum := sha256.New()
	for _, part := range []string{provider, string(org.UID), string(t.UID), s.image, fmt.Sprint(s), string(unnamed), string(served)} {
		fmt.Fprintf(sum, "%d:%s", len(part), part)
	}
	out := small{name: "t-" + hex.EncodeToString(sum.Sum(nil))[:32]}
	named, err := config(out.name)
	if err != nil {
		return none, err
	}
	if len(named)+len(served) > mostFiles {
		return none, cannot("the document and its rules are too large for a ConfigMap")
	}
	// 4. Its objects.
	out.host = out.name + "." + s.namespace + ".svc.cluster.local"
	out.calls = target{host: out.host, path: "/mcp", port: callsPort}
	out.objects = smallObjects(s, provider, org, t, out.name, string(named), string(served), callsOf(t.API.Server, approved))
	return out, nil
}

// apiAt is the address of a Tool's API. It must be a Service in the Org's own namespace, as for an mcp backend: it gets the user's token
// (backendOf).
func apiAt(server string, org drivers.Org) (*url.URL, error) {
	if checks.AddressError(server, org.Name) != "" {
		return nil, &drivers.Error{Reason: "HostNotAllowed", Message: "the document's server " + checks.AddressError(server, org.Name)}
	}
	u, err := url.Parse(server)
	switch {
	case err != nil || !inCluster(u.Hostname()):
		return nil, &drivers.Error{Reason: "HostNotAllowed", Message: "agentgateway's driver sends a Tool's calls, with the user's token, only to a Service in the Org's own namespace, " + org.Name}
	case u.Scheme != "http":
		return nil, cannot("agentgateway's driver reaches the API of an openapi Tool over http only, and not over TLS yet")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "" || !path(u.EscapedPath()) || u.EscapedPath() != u.Path || len(server) > 1024:
		return nil, &drivers.Error{Reason: "HostNotAllowed", Message: "the document's server must have a plain path, and no user, query or fragment"}
	}
	return u, nil
}

// asJSON writes JSON as it is, without escapes for HTML. The keys of a map are in order.
func asJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, cannot("the document or its rules can't be written as JSON")
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// onlyApproved is the document with only the operations that were approved, each at the method and path that was approved. It also gives what a
// call of each may have in its arguments: the groups `path`, `query`, `header` and `body`, and in `query` the names of the parameters.
//
// It refuses what agentgateway 1.8.1 can't load, or would load and serve wrongly. One such operation would stop the whole small gateway.
func onlyApproved(document []byte, approved map[string]drivers.Call) ([]byte, map[string]map[string][]string, error) {
	var doc map[string]any
	d := json.NewDecoder(bytes.NewReader(document))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		return nil, nil, cannot("the document can't be read")
	}
	// 1.8.1 starts with some documents of version 3.1, and stops with others.
	if v, _ := doc["openapi"].(string); !strings.HasPrefix(v, "3.0.") {
		return nil, nil, cannot("agentgateway 1.8.1 serves documents of OpenAPI 3.0 only")
	}
	arguments := map[string]map[string][]string{}
	paths, _ := doc["paths"].(map[string]any)
	for at, v := range paths {
		item, _ := v.(map[string]any)
		kept := map[string]any{}
		for key, v := range item {
			op, _ := v.(map[string]any)
			id, _ := op["operationId"].(string)
			call, ok := approved[id]
			if key == "parameters" || !ok || call.Path != at || !strings.EqualFold(call.Method, key) {
				continue
			}
			groups, err := argumentsOf(doc, item, op)
			if err != nil {
				return nil, nil, err
			}
			arguments[id], kept[key] = groups, op
		}
		if len(kept) == 0 {
			delete(paths, at)
			continue
		}
		if p, ok := item["parameters"]; ok {
			kept["parameters"] = p
		}
		paths[at] = kept
	}
	if len(arguments) != len(approved) || len(approved) == 0 {
		return nil, nil, cannot("the document doesn't have each approved operation at its approved method and path")
	}
	out, err := asJSON(doc)
	return out, arguments, err
}

// argumentsOf is what a call of an operation may have in its arguments.
func argumentsOf(doc, item, op map[string]any) (map[string][]string, error) {
	groups := map[string][]string{}
	for _, from := range []any{item["parameters"], op["parameters"]} {
		if from == nil {
			continue
		}
		list, ok := from.([]any)
		if !ok {
			return nil, cannot("the document has parameters that aren't a list")
		}
		for _, p := range list {
			p, ok := component(doc, p, "parameters")
			if !ok {
				return nil, cannot("the document has a parameter that can't be found")
			}
			name, _ := p["name"].(string)
			in, _ := p["in"].(string)
			if _, safe := quoted(name); !safe {
				return nil, cannot("a parameter's name has a character that the driver doesn't put in a rule")
			}
			if in != "path" && in != "query" && in != "header" {
				return nil, cannot("agentgateway 1.8.1 can't send a parameter in a cookie")
			}
			if _, ok := p["schema"].(map[string]any); !ok {
				return nil, cannot("agentgateway 1.8.1 needs a schema for each parameter, and can't load one that's given as content")
			}
			if !slices.Contains(groups[in], name) {
				groups[in] = append(groups[in], name)
			}
		}
	}
	if given, ok := op["requestBody"]; ok {
		body, ok := component(doc, given, "requestBodies")
		content, _ := body["content"].(map[string]any)
		asJSON, isJSON := content["application/json"].(map[string]any)
		_, isBytes := content["application/octet-stream"]
		// For any other type, 1.8.1 gives the tool no body, and calls the API without one.
		if !ok || (!isJSON && !isBytes) || (isJSON && asJSON["schema"] == nil) {
			return nil, cannot("agentgateway 1.8.1 sends a body only as application/json with a schema, or as application/octet-stream")
		}
		groups["body"] = nil
	}
	for _, names := range groups {
		slices.Sort(names)
	}
	return groups, nil
}

// component is an object of the document, or the one in its components that it references.
func component(doc map[string]any, v any, section string) (map[string]any, bool) {
	o, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	ref, ok := o["$ref"].(string)
	if !ok {
		return o, o["$ref"] == nil
	}
	name, ok := strings.CutPrefix(ref, "#/components/"+section+"/")
	if !ok || strings.Contains(name, "/") {
		return nil, false
	}
	components, _ := doc["components"].(map[string]any)
	all, _ := components[section].(map[string]any)
	o, ok = all[strings.NewReplacer("~1", "/", "~0", "~").Replace(name)].(map[string]any)
	return o, ok && o["$ref"] == nil // 1.8.1 follows one reference, and not a second
}

// smallConfig is the small gateway's own file, as JSON, which is YAML too.
func smallConfig(name, host string, port int, prefix string, arguments map[string]map[string][]string) ([]byte, error) {
	if prefix == "" {
		prefix = "/" // without a path here, 1.8.1 takes the one of the document's server
	}
	rule, names := argumentsRule(arguments)
	route := func(path string, policies, more map[string]any) map[string]any {
		r := map[string]any{"matches": []any{map[string]any{"path": map[string]any{"exact": path}}}, "policies": policies}
		maps.Copy(r, more)
		return r
	}
	bind := func(port int, route map[string]any) map[string]any {
		return map[string]any{"port": port, "listeners": []any{map[string]any{"routes": []any{route}}}}
	}
	allow := func(rule string) map[string]any {
		return map[string]any{"rules": []any{map[string]any{"allow": rule}}}
	}
	headers := make([]string, len(passed))
	for i, h := range passed {
		headers[i] = `"` + h + `"`
	}
	return asJSON(map[string]any{
		"config": map[string]any{"adminAddr": "off", "statsAddr": "off", "readinessAddr": fmt.Sprintf("0.0.0.0:%d", readyPort)},
		"binds": []any{
			bind(callsPort, route("/mcp", map[string]any{
				// If this expression is wrong, 1.8.1 passes on every header, and says nothing. TestTheRealSmallGateway looks at what the API gets.
				"transformations": map[string]any{"request": map[string]any{"replace": "request.headers.filterKeys(k, k in " + list(headers) + ")"}},
				"authorization":   allow(rule),
				// The first gateway decides who may call what. This only refuses what the document shouldn't have.
				"mcpAuthorization": allow("mcp.tool.name in " + list(names)),
				"timeout":          map[string]any{"requestTimeout": longestTool, "backendRequestTimeout": longestTool},
			}, map[string]any{"backends": []any{map[string]any{"mcp": map[string]any{"targets": []any{map[string]any{
				"name": "api",
				// The host is the approved one, and never the document's. The document is a file: 1.8.1 would replace variables in inline text, and
				// fetch an address itself.
				"openapi": map[string]any{"host": host, "port": port, "path": prefix, "schema": map[string]any{"file": smallFiles + "/openapi.json"}},
			}}}}}})),
			bind(hashPort, route(smallPath(name), map[string]any{"directResponse": map[string]any{"status": 200, "body": name}}, nil)),
		},
	})
}

// argumentsRule is the rule that refuses a call with arguments that the document doesn't have. Without it, 1.8.1 sends every query parameter that
// the model gives. It's on the route: a rule for MCP tools can't see the arguments. It also gives the names of the operations.
func argumentsRule(arguments map[string]map[string][]string) (string, []string) {
	var operations, names []string
	for _, id := range slices.Sorted(maps.Keys(arguments)) {
		q, _ := quoted(id)
		names = append(names, q)
		var groups []string
		for _, group := range slices.Sorted(maps.Keys(arguments[id])) {
			var parameters []string
			for _, p := range arguments[id][group] {
				q, _ := quoted(p)
				parameters = append(parameters, q)
			}
			groups = append(groups, `"`+group+`": `+list(parameters))
		}
		operations = append(operations, q+": {"+strings.Join(groups, ", ")+"}")
	}
	const params = "json(request.body).params"
	has := "{" + strings.Join(operations, ", ") + "}"
	return `request.method != "POST" || json(request.body).method != "tools/call" || (` +
		params + ".name in " + has + " && (!has(" + params + ".arguments) || " +
		params + ".arguments.all(g, g in " + has + "[" + params + `.name] && (g == "body" || ` +
		params + ".arguments[g].all(p, p in " + has + "[" + params + ".name][g])))))", names
}

// smallObjects are the small gateway's Kubernetes objects, in the order that they must be written: the NetworkPolicy before the pods that it's for.
func smallObjects(s smallSettings, provider string, org drivers.Org, t drivers.Tool, name, config, document, calls string) []map[string]any {
	labels := map[string]any{ownerLabel: string(org.UID), gatewayLabel: provider, partLabel: "tools", managedBy: "loopstrata",
		smallLabel: name, toolLabel: string(t.UID)}
	object := func(apiVersion, kind, key string, value any) map[string]any {
		return map[string]any{"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]any{"name": name, "namespace": s.namespace, "labels": maps.Clone(labels)}, key: value}
	}
	files := object("v1", "ConfigMap", "data", map[string]any{"config.json": config, "openapi.json": document})
	files["immutable"] = true // a small gateway never gets another document
	deployment := object("apps/v1", "Deployment", "spec", smallDeployment(name, s.image, maps.Clone(labels)))
	deployment["metadata"].(map[string]any)["annotations"] = map[string]any{callsAnnotation: calls, toolAnnotation: org.Name + "/" + t.Name}
	return []map[string]any{
		object("networking.k8s.io/v1", "NetworkPolicy", "spec", smallNetwork(s, org, name)),
		files,
		object("v1", "Service", "spec", map[string]any{
			"selector": map[string]any{smallLabel: name},
			"ports": []any{map[string]any{"name": "calls", "protocol": "TCP", "port": int64(callsPort), "targetPort": int64(callsPort)},
				map[string]any{"name": "hash", "protocol": "TCP", "port": int64(hashPort), "targetPort": int64(hashPort)}},
		}),
		deployment,
	}
}

// smallPods selects the pods of one small gateway.
func smallPods(name string) map[string]any {
	return map[string]any{"matchLabels": map[string]any{smallLabel: name}}
}

// smallNetwork is the NetworkPolicy of a small gateway. Only the first gateway may call it, since that makes all the checks. It may only look up names,
// and call the Org's own namespace.
func smallNetwork(s smallSettings, org drivers.Org, name string) map[string]any {
	in := func(namespace string) map[string]any {
		return map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": namespace}}
	}
	return map[string]any{
		"podSelector": smallPods(name), "policyTypes": []any{"Ingress", "Egress"},
		"ingress": []any{map[string]any{
			"from":  []any{map[string]any{"namespaceSelector": in(s.gatewayNamespace), "podSelector": map[string]any{"matchLabels": map[string]any{copyLabel: s.gateway}}}},
			"ports": []any{map[string]any{"protocol": "TCP", "port": int64(callsPort)}, map[string]any{"protocol": "TCP", "port": int64(hashPort)}},
		}},
		"egress": []any{
			map[string]any{
				"to":    []any{map[string]any{"namespaceSelector": in("kube-system"), "podSelector": map[string]any{"matchLabels": map[string]any{"k8s-app": "kube-dns"}}}},
				"ports": []any{map[string]any{"protocol": "UDP", "port": int64(53)}, map[string]any{"protocol": "TCP", "port": int64(53)}},
			},
			// The Org's whole namespace, and not only the API: a NetworkPolicy sees the pods behind a Service, and their labels and ports aren't
			// known here. The host in the file is the API's.
			map[string]any{"to": []any{map[string]any{"namespaceSelector": in(org.Name)}}},
		},
	}
}

// smallDeployment is the program of a small gateway. It has no account in the cluster, no rights on its node, and can't write to its own disk.
func smallDeployment(name, image string, labels map[string]any) map[string]any {
	return map[string]any{
		// One copy: a client's MCP session is in the memory of the copy that opened it. It wasn't tried with more.
		"replicas": int64(1),
		"selector": smallPods(name),
		"template": map[string]any{
			"metadata": map[string]any{"labels": labels},
			"spec": map[string]any{
				"automountServiceAccountToken":  false,
				"terminationGracePeriodSeconds": int64(5),
				"enableServiceLinks":            false,
				"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": int64(65532), "runAsGroup": int64(65532),
					"seccompProfile": map[string]any{"type": "RuntimeDefault"}},
				"containers": []any{map[string]any{
					"name": "gateway", "image": image, "args": []any{"-f", smallFiles + "/config.json"},
					"ports": []any{map[string]any{"name": "calls", "containerPort": int64(callsPort)}, map[string]any{"name": "hash", "containerPort": int64(hashPort)},
						map[string]any{"name": "ready", "containerPort": int64(readyPort)}},
					"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/healthz/ready", "port": "ready"}, "periodSeconds": int64(2)},
					// Measured on 25 Dec 2026: 20 MB, and 143 MB for a moment at the start with a document of 931 KiB. No CPU limit, so that it
					// doesn't slow calls down.
					"resources": map[string]any{"requests": map[string]any{"cpu": "10m", "memory": "32Mi"}, "limits": map[string]any{"memory": "256Mi"}},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
						"capabilities": map[string]any{"drop": []any{"ALL"}}},
					"volumeMounts": []any{map[string]any{"name": "files", "mountPath": smallFiles, "readOnly": true}},
				}},
				"volumes": []any{map[string]any{"name": "files", "configMap": map[string]any{"name": name}}},
			},
		},
	}
}

// callsOf is a hash of each call. The server's path can hold a token, so nothing here can be read.
func callsOf(server string, approved map[string]drivers.Call) string {
	var out []string
	for id, c := range approved {
		b, _ := asJSON([]string{server, id, c.Method, c.Path})
		sum := sha256.Sum256(b)
		out = append(out, hex.EncodeToString(sum[:])[:32])
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}
