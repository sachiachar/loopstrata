# The console's demo

Agents, Evals, a Loop and the rights they get, for the Org in [acme/](../acme/). The [console](../../src/console/README.md) loads `acme/` first and then this folder,
whose AccessPolicy replaces Acme's. `generate.py` checks the two together.

The images and repositories don't exist: they only have to look right in the console. The people you sign in as are in
[people.yaml](../../src/console/people.yaml), and what the agents are asked in [traces.py](../../src/console/traces.py).
