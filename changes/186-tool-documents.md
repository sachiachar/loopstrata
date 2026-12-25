### Added

- The gateways' loop gives a gateway's driver the checked OpenAPI document of each approved Tool, and where its calls go ([the driver contract](docs/DRIVERS.md)). The controller keeps an old copy of a document [while a gateway may still use it](docs/CONTROLLER.md#keeping-the-copy). No driver serves these documents yet.
