### Security

- Loopstrata is now designed for Substrate 1.1.0, whose sandboxes use gVisor `20261207.3`. The gVisor releases of 1.0.1 have published flaws: together they let an image become root on the node. [COMPATIBILITY.md](docs/COMPATIBILITY.md#the-gvisor-release) has the lowest release that we accept, `20261130.0`.

### Changed

- **Before you upgrade:** move Substrate to 1.1.0, with [its own guide](https://github.com/agent-substrate/substrate/blob/v1.1.0/docs/guides/upgrade.md). [What changes for us](docs/COMPATIBILITY.md#from-101-to-110) is short.
- **A sandbox that's larger than every worker** still gets the reason that no worker has room. Substrate 1.1.0 answers with another code for it. Without this change, the status would have blamed the agent's image.
