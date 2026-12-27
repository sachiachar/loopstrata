### Changed

- The tests use Keycloak 26.8.4, which corrects security problems of 26.8.3. The driver and `agent-proxy`'s token checks [passed with it](tests/keycloak/README.md#results). The joint run and the run with two customers haven't run with it yet ([#257](https://github.com/sachiachar/loopstrata/issues/257)).
