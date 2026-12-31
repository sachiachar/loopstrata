### Added

- [A catalogue of the published images](src/controller/README.md#the-images): `python3 src/release/images.py` lists releases and daily images apart, each with its version, time, commit and digest. Each run of the workflow for images shows it too ([#359](https://github.com/sachiachar/loopstrata/issues/359)).

### Changed

- A release no longer deletes the daily images. Each stays until 30 days after the release that follows it, so a cluster that runs one has time to change ([#359](https://github.com/sachiachar/loopstrata/issues/359)).
- A second daily image on one day gets a version of its own, such as `0.3.0-dev.20261231.2`. Before, the first one lost its version ([#359](https://github.com/sachiachar/loopstrata/issues/359)).
