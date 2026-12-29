### Changed

- In `examples/acme`, `service-agent` no longer moves to a cheaper model when its budget for the day is spent: its calls are refused until the next day. Only the console's demo keeps `budget.then`. agentgateway [can't make that switch by itself](https://github.com/sachiachar/loopstrata/issues/119#issuecomment-8173582703) ([#119](https://github.com/sachiachar/loopstrata/issues/119)).
