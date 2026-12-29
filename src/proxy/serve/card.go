package serve

import (
	"encoding/json"
	"errors"
	"strconv"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/proxy/message"
)

// These are A2A 1.0's, as far as the proxy needs them. docs/AGENT-PROXY.md#the-agent-card
type card struct {
	Name            string           `json:"name"`
	Description     string           `json:"description"`
	Interfaces      []cardInterface  `json:"supportedInterfaces"`
	Version         string           `json:"version"`
	Capabilities    map[string]bool  `json:"capabilities"`
	SecuritySchemes map[string]any   `json:"securitySchemes"`
	Security        []map[string]any `json:"securityRequirements"`
	Input           []string         `json:"defaultInputModes"`
	Output          []string         `json:"defaultOutputModes"`
	Skills          []map[string]any `json:"skills"`
}

type cardInterface struct {
	URL      string `json:"url"`
	Binding  string `json:"protocolBinding"`
	Protocol string `json:"protocolVersion"`
}

var errHidden = errors.New("the card has hidden text")

// cardText is the card as JSON. The schema refuses hidden text in a card, but one from before that rule can have it.
func cardText(a *v1alpha1.Agent, endpoint, issuer string) ([]byte, error) {
	b, err := json.Marshal(newCard(a, endpoint, issuer))
	if err == nil && message.Hidden(string(b)) {
		return nil, errHidden
	}
	return b, err
}

// newCard needs an Agent with a current revision.
func newCard(a *v1alpha1.Agent, endpoint, issuer string) card {
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	c := card{Name: a.Name, Interfaces: []cardInterface{{endpoint, "HTTP+JSON", version}}, Skills: []map[string]any{},
		Version:      strconv.FormatInt(number(a), 10),
		Capabilities: map[string]bool{"streaming": false, "pushNotifications": false},
		SecuritySchemes: map[string]any{"user": map[string]any{"httpAuthSecurityScheme": map[string]any{
			"scheme": "Bearer", "description": "A user's token for this agent, from " + issuer}}},
		Security: []map[string]any{{"schemes": map[string]any{"user": map[string]any{"list": []string{}}}}},
		Input:    []string{"text/plain"}, Output: []string{"text/plain"}}
	if a.Spec.Card != nil {
		c.Description = text(a.Spec.Card.Description)
		for _, s := range a.Spec.Card.Skills {
			c.Skills = append(c.Skills, map[string]any{"id": s.Name, "name": s.Name, "description": text(s.Description), "tags": []string{}})
		}
	}
	return c
}

// number is the current revision's. It's 0 if none serves.
func number(a *v1alpha1.Agent) int64 {
	if r := a.Status.Revisions; r != nil && r.Current != nil && r.Current.Number != nil {
		return *r.Current.Number
	}
	return 0
}
