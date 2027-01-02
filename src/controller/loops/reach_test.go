package loops

import (
	"reflect"
	"testing"

	"loopstrata.org/controller/drivers"
)

// An agent's way to an address of the platform's has that address's host and port. A port that doesn't exist is refused, and never cut to another one.
func TestTheWayToAnAddressOfThePlatform(t *testing.T) {
	for address, want := range map[string]drivers.Reach{
		"http://broker.loopstrata-system.svc:8080": {Hosts: []string{"broker.loopstrata-system.svc"}, Ports: []int{8080}, Plain: true},
		"https://Traces.example.net/api":           {Hosts: []string{"traces.example.net"}},
		"https://traces.example.net:65535":         {Hosts: []string{"traces.example.net"}, Ports: []int{65535}},
	} {
		if got, err := platformReach(address, nil); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", address, got, err)
		}
	}
	// 4294967739 is 443 in 32 bits.
	for _, address := range []string{"", "broker", "https://", "https://traces.example.net:65536", "https://traces.example.net:4294967739", "https://traces.example.net:0"} {
		if got, err := platformReach(address, nil); err == nil {
			t.Errorf("%q: %+v, and not refused", address, got)
		}
	}
}
