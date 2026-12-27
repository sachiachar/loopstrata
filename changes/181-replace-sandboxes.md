### Added

- When an agent loses a host or a credential, the controller [replaces its sandboxes](docs/CONTROLLER.md#connections-that-stay-open), since open connections stay open there. The status names them in the new list `status.revisions.current.replacing`. After 15 minutes the controller waits no longer, and that can cut off requests. It was tested with stand-ins for the products.
- For who writes a driver for sandboxes: it has two more calls. `Reaches` says what a sandbox may reach now, and `Stop` suspends one.

### Changed

- **Before you upgrade:** install [crds/](crds/) again, for the new list.
