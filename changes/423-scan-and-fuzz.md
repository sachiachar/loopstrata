### Security

- CodeQL scans our own code on each pull request and once a week: Go, Python, JavaScript and the workflows. [VULNERABILITIES.md](docs/VULNERABILITIES.md#flaws-in-our-own-code) says what happens with a finding.
- Each fuzz test runs for 10 minutes every night. Two are new, for what the reader reads: OpenAPI documents, and the answers of an MCP server.

### Fixed

- A port above 65535 in an address of the platform's is refused. Before, an agent's egress rule could get another port. Only who sets up the platform can write such an address.
- In the console, an address with a wrong page name, such as `constructor`, says that there's no such page.
