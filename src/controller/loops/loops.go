// Package loops has what the controller does for each kind: a file for each. docs/CONTROLLER.md#each-kind has the design, and engine runs them.
package loops

import "loopstrata.org/controller/engine"

// All is the loops that the program runs.
var All = []engine.Loop{Platform, Org, Model, EgressProfile, Tool, AccessPolicy, Gateways, Agent, Routes}
