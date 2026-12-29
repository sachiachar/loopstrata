### Added

- Dockerfiles for [`agent-proxy`](src/proxy/Dockerfile) and [the identity broker](src/broker/Dockerfile). The workflow for images builds and publishes them with those of the controller and the reader. The first daily images of the two came on 28 December 2026 ([#99](https://github.com/sachiachar/loopstrata/issues/99)).

### Changed

- The daily images are built after a change to any of the four programs, and also if one of them has no image ([#99](https://github.com/sachiachar/loopstrata/issues/99)).
