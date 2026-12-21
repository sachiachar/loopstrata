### Changed

- `examples/acme` and the console's demo use Keycloak for sign-in, and agentgateway as the Platform's gateways. The Org `acme` has gateways of its own, with the driver `akamai-ai-api-manager`. agentgateway's driver can't enforce Acme's limits and budgets yet ([issue 119](https://github.com/sachiachar/loopstrata/issues/119)).
- In the demo, an Org that you add uses agentgateway. The checks then say that the `in-house` models aren't available to it, because agentgateway's driver can't sign in with OAuth yet.
