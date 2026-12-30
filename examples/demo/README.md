# The console's demo

More agents, an Eval, a Loop and the rights they get, for the Org in [acme/](../acme/). The [console](../../src/console/README.md) loads `acme/` first and then this folder.
A resource here replaces Acme's of the same name: the Platform, the Org, the Knowledge, the AccessPolicy and `service-agent`. `generate.py` checks the two together.

**In the demo, Acme has gateways of its own,** with the driver `akamai-ai-api-manager`. It's described to have what the demo shows and agentgateway's driver lacks: approvals, a cheaper model after a budget, another model after a failure, OAuth, a firewall and masking. The controller has no code for that driver. In `acme/`, Acme uses the Platform's gateway, agentgateway.

An Org that you add uses agentgateway too, unless it names another. That driver can't sign in with OAuth yet, so the checks then say that the `in-house` models aren't available.

**When `service-agent` has spent its budget for the day, the demo moves it to a cheaper model** (`budget.then`). In `acme/`, its calls are refused until the next day. agentgateway can't make that switch by itself
([issue 339](https://github.com/sachiachar/loopstrata/issues/339)).

**Much of this comes after version 1 of the controller,** which refuses it: `session` and `task` agents, conversations in Evals, the Memory, the Loop, the code
sandbox, `approvals` and `embeddingModel`. `acme/` has only [what version 1 accepts](../../docs/CONTROLLER.md#what-version-1-covers).

The images and repositories don't exist: they only have to look right in the console. The people you sign in as are in
[people.yaml](../../src/console/people.yaml), and what the agents are asked in [traces.py](../../src/console/traces.py).
