### Changed

- A deploy of a gateway writes only the `live-<org>--<provider>` records of the Orgs that it changes. The record `live--<provider>` names the others in a new field, `kept`. Before, each deploy wrote every Org's record twice. Records of the version before still work ([#155](https://github.com/sachiachar/loopstrata/issues/155)).
