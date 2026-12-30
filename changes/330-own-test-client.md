### Fixed

- `tests/cluster/sandboxes.sh` no longer replaces a real `agent-proxy` on the cluster: its pod has a name, a label and a NetworkPolicy of its own. It also stops before it would restart Substrate's router beside a real `agent-proxy`. `proxy-questions.sh` doesn't start there at all ([#330](https://github.com/sachiachar/loopstrata/issues/330)).
