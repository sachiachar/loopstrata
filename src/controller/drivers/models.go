package drivers

// ModelService is the part `model-api`: a service that serves models, such as Anthropic's.
//
// The controller never calls a model. The model gateway does, and signs in there. So this is the smallest interface: where is the service, and
// does it answer?
type ModelService interface {
	Driver

	// Address is where the model gateway sends the calls: the whole address, with its scheme, such as `https://api.example.net`. It's fixed in the
	// driver's code, or it's the provider's url.
	//
	// It only works out the answer, and calls nobody. It gets the provider without its key. The gateway sends the key there only if its Secret
	// names the host. With an empty address, or one that the gateway can't use, the Model isn't served.
	Address(Provider) string
}
