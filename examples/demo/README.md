# The console's demo

More agents, an Eval, a Loop and the rights they get, for the Org in [acme/](../acme/). The [console](../../src/console/README.md) loads `acme/` first and then this folder.
A resource here replaces Acme's of the same name: the Platform, the Knowledge, the AccessPolicy and `service-agent`. `generate.py` checks the two together.

**Acme has gateways of its own,** which can enforce its limits, budgets and approvals. An Org that you add uses the Platform's gateway, agentgateway, unless it names another. That driver can't sign in with OAuth yet, so the checks
then say that the `in-house` models aren't available.

**Much of this comes after version 1 of the controller,** which refuses it: `session` and `task` agents, conversations in Evals, the Memory, the Loop, the code
sandbox, `approvals` and `embeddingModel`. `acme/` has only [what version 1 accepts](../../docs/CONTROLLER.md#what-version-1-covers).

The images and repositories don't exist: they only have to look right in the console. The people you sign in as are in
[people.yaml](../../src/console/people.yaml), and what the agents are asked in [traces.py](../../src/console/traces.py).
