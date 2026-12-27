### Added

- The [driver for Substrate](src/controller/drivers/sandboxes/substrate/sandboxes.go) makes templates, starts and removes sandboxes, and limits what each may reach. A sandbox gets its egress policy before it runs. [It ran on a real cluster](tests/cluster/README.md#the-driver), with test agents. No loop starts an agent yet.
- An agent finds the certificate authorities to trust in [three variables](docs/AGENT-GUIDE.md#what-youre-given): `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE` and `NODE_EXTRA_CA_CERTS`.
