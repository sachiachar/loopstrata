### Added

- If the identity broker's or the traces' address changes, the controller [rolls](docs/CONTROLLER.md#when-the-platforms-part-changes) each running Agent to new sandboxes. No new version is needed. The old sandboxes serve until all the new ones answer. If these don't start, `RevisionReady` says `RollFailed`.
- With fewer `replicas`, the controller deletes the sandboxes that are too many. It first waits until no request can be under way there.
- A sandbox that crashed three times in 10 minutes is tried again only every 5 minutes. `RevisionReady` then says `Crashing`.
