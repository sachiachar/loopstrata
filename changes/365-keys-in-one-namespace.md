### Added

- [Decision 0022](docs/decisions/0022-one-place-for-all-keys.md): a Platform admin puts every key in the controller's namespace, and the controller does the rest. So no key waits for a cluster admin ([#365](https://github.com/sachiachar/loopstrata/issues/365)).
- The annotation `loopstrata.org/org` on a Secret names the one Org that may use it. An admission policy keeps it from being changed: install [policies/controller.yaml](policies/controller.yaml) again ([#365](https://github.com/sachiachar/loopstrata/issues/365)).
