### Added

- The controller has metrics now, at `/metrics` on port 9090, over TLS. They show the conditions that aren't `True`, Holds that aren't `Stopped`, and how late each loop is. A reader needs [a token, a right and a label](docs/CONTROLLER.md#who-may-read-the-metrics) ([#283](https://github.com/sachiachar/loopstrata/issues/283)).

### Changed

- The controller may now ask the API server who a token belongs to, and whether that account may read the metrics. Install [controller-rights.yaml](policies/controller-rights.yaml) again before the new version ([#283](https://github.com/sachiachar/loopstrata/issues/283)).
- In the controller's log, each loop has a name of its own. Before, the three loops for Tools were all `tool`, for example ([#283](https://github.com/sachiachar/loopstrata/issues/283)).
