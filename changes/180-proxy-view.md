### Added

- The first part of `agent-proxy`, in [src/proxy/](src/proxy/README.md): its view of the cluster. It knows Orgs, Agents, Holds and the two records of each Org, and refuses to answer when that is more than 30 seconds old. No program uses it yet. [policies/agent-proxy-rights.yaml](policies/agent-proxy-rights.yaml) has its rights: it only reads.
