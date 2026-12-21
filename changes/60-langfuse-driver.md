### Added

- The driver `langfuse`, for traces: [its skill](.claude/skills/driver-langfuse/SKILL.md) says how to set it up. It checks that a project is the Org's, and that its key can't read traces. It makes neither, since only a licence gives Langfuse an API for that. What it depends on was tried by hand with Langfuse 4.101.0. [A test](tests/langfuse/README.md) runs the controller with a real Langfuse. Langfuse runs on your computer or in the test cluster. The test passed with Langfuse in the cluster.
- The controller judges an Org's `TracesReady`, and puts [the key for traces](docs/CONTROLLER.md#the-key-for-traces) in the Secret `traces` in the Org's namespace. A key that can read traces goes to no Org, with the new reason `KeyCanRead`.

### Changed

- **Two Orgs can't share one Langfuse provider any more.** The driver no longer has `org-projects`, which was never true without a licence. Give each Org a provider of its own, in its `use.traces`. The console's *Add an Org* [doesn't ask for one yet](src/console/README.md#add-a-second-org).
- The controller may keep one Secret, `traces`, in an Org's namespace, and may bind the ClusterRole `loopstrata-org`. Install [policies/controller-rights.yaml](policies/controller-rights.yaml) again.
