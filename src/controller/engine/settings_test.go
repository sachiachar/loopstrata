package engine

import (
	"strings"
	"testing"
	"time"
)

// The controller doesn't start with a wrong address of the broker or the proxy, or a wrong longest request. The message names the
// setting.
//
// Rule: docs/CONTROLLER.md#settings
func TestSettingsThatCantBeUsed(t *testing.T) {
	good := Settings{Broker: "https://broker.example.net:8443", AgentProxy: "agents.example.net", LongestRequest: MostRequest}
	if err := good.wrong(); err != nil {
		t.Error(err)
	}
	for flag, change := range map[string][]func(*Settings){
		"--identity-broker": {func(s *Settings) { s.Broker = "" }, func(s *Settings) { s.Broker = "http://broker.example.net" }, func(s *Settings) { s.Broker = "https://" },
			func(s *Settings) { s.Broker = "https://a:b@broker.example.net" }, func(s *Settings) { s.Broker = "https://broker.example.net?a=b" }},
		"--agent-proxy":     {func(s *Settings) { s.AgentProxy = "" }, func(s *Settings) { s.AgentProxy = "https://agents.example.net" }, func(s *Settings) { s.AgentProxy = "agents.example.net/x" }},
		"--longest-request": {func(s *Settings) { s.LongestRequest = 0 }, func(s *Settings) { s.LongestRequest = MostRequest + time.Second }},
	} {
		for n, c := range change {
			s := good
			c(&s)
			if err := s.wrong(); err == nil || !strings.Contains(err.Error(), flag) {
				t.Errorf("%s, %d: %v", flag, n, err)
			}
		}
	}
}
