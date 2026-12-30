### Changed

- **Breaking:** each Org names its own trace store, in the new field `traces`. The Platform's and the Org's `use.traces` are gone. A store that's wrong or down shows in the Org's `TracesReady`, and no longer in the Platform's `Reachable`. To move ([#343](https://github.com/sachiachar/loopstrata/issues/343)):
  1. Stop the controller. Agents keep running.
  2. Install [crds/](crds/) again.
  3. Copy the store's `driver`, `url`, `credential` and `config` from the Platform's `providers` to `traces` of the Org that uses it. Then remove that provider and each `use.traces`.
  4. Start the new controller. It writes the Org's Secret `traces` again. The Secret can be missing for a moment, and traces sent then are lost.
- The controller looks each minute at an Org whose `TracesReady` is `False`, and no longer every 10 minutes. So a key that comes after the Org is found soon ([#343](https://github.com/sachiachar/loopstrata/issues/343)).
- In the console, *Add an Org* asks for the Org's trace store. *Connect the platform* no longer does ([#343](https://github.com/sachiachar/loopstrata/issues/343)).
