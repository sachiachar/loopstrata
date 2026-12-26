### Changed

- A Tool stays live if its OpenAPI document can't be read any more. The gateway goes on with [the last checked copy](docs/CONTROLLER.md#a-document-that-cant-be-read-any-more), and the Tool's `OperationsFound` shows the fault. Before, the Tool went after about 30 seconds ([issue 214](https://github.com/sachiachar/loopstrata/issues/214)).
