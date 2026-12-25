### Added

- `agent-proxy` is a program now, in [src/proxy/cmd/agent-proxy/](src/proxy/README.md#run-it). It tells the controller [which Holds it refuses for](docs/AGENT-PROXY.md#the-address-for-the-controller), and names one only when nothing that the Hold stops is under way. It has no port for users yet, so it answers no user's request. No controller asks it yet.
