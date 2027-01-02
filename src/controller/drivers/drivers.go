// Package drivers has the interfaces between the controller and the products, such as Keycloak. It names no product's details.
// docs/DRIVERS.md has the contract in words.
//
// # How it fits together
//
// A loop of the controller watches our resources. When something outside must change, it calls a driver. The driver calls the product:
//
//	a resource changes  ->  loop (../loops/)  ->  interface (this package)  ->  driver (<module>/<provider>/)  ->  product
//
// A loop knows only the interface. So another product needs another driver, and no change to a loop.
//
// # Where to look
//
// There's one interface for each part of the platform. Each includes Driver, which every driver must do:
//
//	drivers.go     Driver        what every driver does: say where its key goes, and check that the product answers
//	identity.go    Identity      people sign in, and each agent has an account
//	gateway.go     Gateway       every call to a model or a tool is checked
//	sandboxes.go   Sandboxes     agents run, apart from each other
//	models.go      ModelService  a service that serves models, behind the gateway
//	traces.go      Traces        what agents did is kept
//
// The other files help every driver:
//
//	credential.go  Credential    a key that can only go to the hosts that its Secret names
//	errors.go      Error         why something can't be done: TryAgain, Refused or NotOurs
//	log.go         Changed       the log line for each change at a product
//	               Called        the debug line for each call to a product
//	reach.go       Reach         what a sandbox may connect to
//
// # The rules for every driver
//
//  1. A method can be called again at any point. The second call finds the work done, and changes nothing.
//  2. Two calls can come at the same time.
//  3. A method ends when its context ends.
//  4. What a driver makes has its owner's mark, the uid of the Org. Something with another mark, or none, stays as it is: NotOurs.
//  5. What the product can't enforce is refused, with the reason. It's never applied in part without saying so.
//  6. Each error is an *Error, in the driver's own words. It never has the product's answer, a key, an address with a path, or a setting's value.
//  7. Each change at the product gets one log line, with Changed. Each call gets a debug line, with Called. log.go says what never goes in one.
//
// # To write one
//
// Begin with the smallest, modelservices/. Then read traces/langfuse/, which adds a key and an owner mark. cmd/controller/main.go lists the
// drivers that the controller is built with.
package drivers

import (
	"context"

	"k8s.io/apimachinery/pkg/types"
)

// Set is the drivers of a program, by the names that they have in the catalogue, such as "keycloak".
type Set map[string]Driver

// Has says whether the program has the driver, and whether that driver does the part, such as "identity".
//
// It looks at three parts only. For any other part, it's true as soon as the program has the driver: the loop that uses the part then asks for
// the interface itself. gateway.go says why that's so for the gateways.
func (s Set) Has(name, part string) bool {
	d, ok := s[name]
	if !ok {
		return false
	}
	switch part {
	case "identity":
		_, ok = d.(Identity)
	case "sandboxes":
		_, ok = d.(Sandboxes)
	case "traces":
		_, ok = d.(Traces)
	}
	return ok
}

// DefaultSandboxes is the driver of an Org's sandboxes where nobody names a provider for them, as `use.sandboxes` in model.py says.
// It then gets a Provider without a name or an address, and uses the product's usual one.
const DefaultSandboxes = "substrate"

// Driver is what every driver does, whatever its part. The rules at the top of this file hold for each method, here and in the other interfaces.
type Driver interface {
	// Hosts names the other hosts that get the provider's key. The host of the provider's url isn't in the list: everybody knows that one.
	//
	// Examples are the host of a token address in the settings, or of an address that's fixed in the driver's code. For a model service, it's
	// where the model gateway sends the key. Most drivers return nil.
	//
	// The controller compares the list with the hosts that the Secret names. So a person who gives a key decides where it may go.
	Hosts(Provider) []string

	// Check says whether the product answers and takes the key. It's nil if all is well. It changes nothing.
	//
	// A model service gets no key here, since the model gateway signs in to it, and not the controller. So its driver says only whether the
	// address answers.
	Check(context.Context, Provider) error
}

// Org is a customer, and the owner of what a driver makes for it.
//
// The uid is the owner mark. A name can be used again after an Org is deleted. Kubernetes never gives the same uid twice.
type Org struct {
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

// Marked is the Org's name with the first 8 characters of its uid, such as `acme-1a2b3c4d`. It's for a product that can't keep a mark on an
// object: the name is then the mark.
func (o Org) Marked() string { return o.Name + "-" + string(o.UID[:min(8, len(o.UID))]) }

// Provider is one entry of the Platform's `providers`: one installation of a product. engine.Kit makes it from the Platform and the Secret.
//
// A driver gets it with each call and keeps nothing of it. So two installations of a product can use one driver.
type Provider struct {
	Name       string         // the name of the entry in the Platform
	URL        string         // where the product is. Empty if the driver knows the address
	Config     map[string]any // the driver's own settings. They're checked against its description, and have their defaults
	Credential Credential     // the key. Empty if the product needs none, and in the methods that say so
}
