### Added

- Deleting an AccessPolicy takes every right away, and deleting an Agent removes its sandboxes, its identity client and its credential. Each stays until that's done, with the reason `Deleting` or `DeletionBlocked`. Install the new [controller-rights.yaml](policies/controller-rights.yaml) and [identity-broker-rights.yaml](policies/identity-broker-rights.yaml) before the new controller. To delete a whole customer, delete its Agents and its AccessPolicy before its Org ([#396](https://github.com/sachiachar/loopstrata/issues/396)).
