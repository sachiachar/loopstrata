### Fixed

- The identity broker counts a body until the answer ends. Before, it stopped when the gateway began to answer, but the body was still in memory. So many long answers could take more than [the limit for all bodies](docs/IDENTITY-BROKER.md#limits) ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- One Org can't take all of the identity broker's memory for bodies any more. With several Orgs, each gets half at most. `--body-memory` must now have room for two of the largest bodies ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- If another role or agent gets an operation while another Tool of the Org moves, agentgateway's driver keeps it for those who had it and still have it. Before, nobody could use it until the move had ended ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
- The identity broker passes on a gateway's `Retry-After` ([#261](https://github.com/sachiachar/loopstrata/issues/261)).
