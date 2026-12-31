### Fixed

- Two tests of `agent-proxy` no longer fail now and then. `TestReplicasAreReplacedUnderLoad` uses ports that nothing else takes. `TestALateEventUndoesNothing` waits for lists that are newer than its changes ([#349](https://github.com/sachiachar/loopstrata/issues/349)).
