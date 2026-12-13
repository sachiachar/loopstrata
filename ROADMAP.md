<a href="README.md"><img src="src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# Roadmap

What exists today is the schema, its checks and a console over a simulated platform. These versions come next, in this
order. There are no dates: each starts when the one before it works.

1. **v1, what the 30-minute demo needs:** Platform with the drivers it uses, Org, EgressProfile,
   Model, Tool (OpenAPI), Knowledge, AccessPolicy, and Agent with `service`, in an image that needs no
   wrapper: identity,
   grants, gateways, revisions, `agent-proxy`; Eval with `cases`, as the gate; Hold, for Agents and the Org.
2. **v2:** `session` and `task` (with harnesses), their history in a bucket and recovery after a crash, the identity shim, the code sandbox as a Tool; Eval
   with `conversations`, which needs the shim, only reporting at first. Then Memory, with the `okf` driver.
3. **v3:** one framework's runtime image (Pydantic AI or ADK), then `schedule` on tasks; and a second
   driver for identity and for the gateways, to prove the contract before others build on it.
   Until v4, `irreversible` operations are refused in scheduled runs.
4. **v4:** approvals and Loop, with the state database.
5. **Later:** compare with kagent again once its Substrate line is stable ([LANDSCAPE.md](docs/LANDSCAPE.md)).

To suggest a change, or take something on, open an issue ([CONTRIBUTING.md](CONTRIBUTING.md)).
