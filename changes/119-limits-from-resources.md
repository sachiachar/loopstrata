### Added

- [limits.sh](tests/agentgateway/limits.sh) has a second step, `loops`. It takes limits and budgets from Orgs and AccessPolicies, and the controller's own loops bring them to a real agentgateway. It [passed on a cluster](tests/agentgateway/README.md#limits-from-orgs-and-accesspolicies) on 31 December 2026 ([#119](https://github.com/sachiachar/loopstrata/issues/119)).

### Fixed

- After the gateway's driver left out an Org, such as for limits without a `counter`, a change of the provider's settings gave no Org its rights at the new place. The loop waited for rights to go that weren't there. Now it goes on ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
- A change of the agentgateway provider's settings stopped the calls of all Orgs for about 15 minutes. The driver couldn't see that a configuration without any Org was live. Now each copy says so. On a cluster, calls passed again after 33 seconds ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
- While such a change took an Org's rights away, the `Published` of its AccessPolicy and its Tools could still say `True`. Now it says `Unknown`, with `Deploying` ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
