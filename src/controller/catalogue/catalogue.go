// Package catalogue holds what the controller takes from src/schema/model.py and src/drivers/: the drivers' descriptions,
// and the few parts of the model that the checks and the status need. src/schema/generate.py writes the JSON.
package catalogue

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
)

//go:embed drivers.json
var driversJSON []byte

//go:embed model.json
var modelJSON []byte

// Catalogue is every driver by its name, and the features that not every driver has.
type Catalogue struct {
	Drivers  map[string]Driver  `json:"drivers"`
	Features map[string]Feature `json:"features"`
}

// Driver is what a driver says about itself. docs/DRIVERS.md has what each field means.
type Driver struct {
	Parts      []string              `json:"parts"`
	URL        bool                  `json:"url"` // it needs one
	Features   []string              `json:"features"`
	Keys       [][]string            `json:"keys"`
	Auth       string                `json:"auth"`
	KeysByAuth map[string][][]string `json:"keys_by_auth"`
	Config     *Schema               `json:"config"`

	// What its module asks for besides.
	IssuerPerOrg bool `json:"issuer_per_org"` // identity: an Org's tokens have an issuer that no other Org's have
	// FeatureSettings is the setting of a provider that a feature needs, for each feature that the driver has only with it.
	FeatureSettings map[string]string `json:"feature_settings"`
	Hosts           []string          `json:"hosts"`           // model services: the host of an address that's fixed in its code
	Signs           []string          `json:"signs"`           // gateways: how it can sign in to a model service
	ResourceConfig  *Schema           `json:"resource_config"` // knowledge: a Knowledge's config
	Languages       []string          `json:"languages"`       // code
	Longest         string            `json:"longest"`         // code: the longest run, a Go duration
	Most            int               `json:"most"`            // memory: entries for a user
	ReadAPI         string            `json:"read_api"`        // traces
	Reads           []string          `json:"reads"`           // evals: the read_api it needs
	ModelAPI        string            `json:"model_api"`       // evals
}

// Feature is what not every driver can do: the parts it's asked of, and the fields that ask for it.
type Feature struct {
	Parts []string `json:"parts"`
	Asks  string   `json:"asks"`
}

// Model is what the controller needs of the model itself.
type Model struct {
	Conditions       map[string][]string `json:"conditions"`       // each kind's, in their order
	MemoryOperations map[string]string   `json:"memoryOperations"` // a Memory's operations, and the effect of each
	Revision         *Schema             `json:"revision"`         // what makes an Agent's revision, for its defaults only
}

// The files are part of the program, so one that can't be read is a bug: it doesn't start.
var (
	drivers = must[Catalogue](driversJSON)
	model   = must[Model](modelJSON)
)

// Drivers is the catalogue this program was built with.
func Drivers() *Catalogue { return drivers }

// TheModel is the model this program was built with.
func TheModel() *Model { return model }

func must[T any](b []byte) *T {
	v := new(T)
	if err := strict(b, v); err != nil {
		panic(fmt.Sprintf("catalogue: %v", err))
	}
	return v
}

// strict refuses a field it doesn't know. One that's ignored would be a check that isn't made.
func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("more than one value")
	}
	return nil
}

// Enforces says whether the driver has the feature with this provider's config. If it only lacks a setting for it, it names that.
func (d Driver) Enforces(feature string, config map[string]any) (can bool, setting string) {
	if !slices.Contains(d.Features, feature) {
		return false, ""
	}
	if s := d.FeatureSettings[feature]; s != "" && config[s] == nil {
		return false, s
	}
	return true, ""
}

// Without is the catalogue with one feature taken from one driver: for tests of what a product can't do.
func (c *Catalogue) Without(driver, feature string) (*Catalogue, error) {
	d, ok := c.Drivers[driver]
	if !ok || !slices.Contains(d.Features, feature) {
		return nil, fmt.Errorf("driver %q has no feature %q", driver, feature)
	}
	d.Features = slices.DeleteFunc(slices.Clone(d.Features), func(f string) bool { return f == feature })
	less := &Catalogue{Drivers: maps.Clone(c.Drivers), Features: c.Features}
	less.Drivers[driver] = d
	return less, nil
}

// AuthOf says how the model gateway signs in to a model service: its `config.auth`, or the driver's only way.
// It's empty for a driver that isn't in the catalogue or isn't a model service.
func (c *Catalogue) AuthOf(provider map[string]any) string {
	config, _ := provider["config"].(map[string]any)
	if auth, _ := config["auth"].(string); auth != "" {
		return auth
	}
	name, _ := provider["driver"].(string)
	return c.Drivers[name].Auth
}

// KeysOf is the sets of keys a provider's Secret may hold; none if it needs no Secret.
func (c *Catalogue) KeysOf(provider map[string]any) ([][]string, error) {
	name, _ := provider["driver"].(string)
	d, ok := c.Drivers[name]
	if !ok {
		return nil, fmt.Errorf("no driver named %q", name)
	}
	if d.KeysByAuth == nil {
		return d.Keys, nil
	}
	keys, ok := d.KeysByAuth[c.AuthOf(provider)]
	if !ok {
		return nil, fmt.Errorf("driver %q has no such auth", name) // the driver's schema refuses it before
	}
	return keys, nil
}
