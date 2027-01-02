### Changed

- **Deleting an Org now deletes its users.** The controller removes the Org's sandbox space, its realm in Keycloak with all accounts, its namespace and its records. Before that, the Org waits for its own resources, for the gateways, and for a customer's own Pods, Services and PersistentVolumeClaims in the namespace (`NamespaceInUse`). Its project in Langfuse and its keys in the controller's namespace stay. Install the new [controller-rights.yaml](policies/controller-rights.yaml) before the new controller ([#396](https://github.com/sachiachar/loopstrata/issues/396)).
- A driver for identity needs `RemoveOrg`, and one for sandboxes needs `RemoveSpace` ([#396](https://github.com/sachiachar/loopstrata/issues/396)).
