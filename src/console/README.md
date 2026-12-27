<a href="../../README.md"><img src="static/logo.svg" width="64" alt="Loopstrata"></a>

# The console

Set up the platform, define agents, follow their releases, stop them, and see who may do what, without knowing
Kubernetes. [CONSOLE.md](../../docs/CONSOLE.md)
says why it works this way and what comes next.

**The platform behind it is simulated.** The controller can't run an agent yet, and the console doesn't use it. So nothing here runs an agent or reaches any
other system, unless you connect a [Langfuse](#read-traces-from-langfuse). The git repository is real, but temporary.

## Run it

With [uv](https://docs.astral.sh/uv/) and git installed:

```sh
uv run src/console/serve.py          # then open http://127.0.0.1:8700
```

There are two ways to start, and you can change between them on the first page:

- **Explore the demo:** the Org of [examples/acme/](../../examples/acme/), with the agents of [examples/demo/](../../examples/demo/).
- **Set up your own:** nothing is there yet, and the console takes you through it. `--empty` starts this way.

Everything is gone when you stop it, or start over.

## Set up from nothing

*Set up* lists the steps, says who does each, and works out from the platform itself which are done:

1. **Connect the platform** (Priya): sign-in, gateways, models, and extras such as traces. It asks for the names of
   Secrets, never for a password or key.
2. **Add an Org** (Priya): its name, its users' roles and its limits.
3. **Connect a tool** (Noor). Optional.
4. **Define the first agent** (Ana).
5. **Approve the rights** (Sam): what the agent may use, and which roles may use its tools.

Nothing is installed: the result is the same files in git that you'd write by hand.

## Try this in the demo

1. Sign in as **Ana**, of the agent's team. Choose *New agent*, and pick some tools and a model.
2. Request it. You get two changes: the agent, which Ana can merge, and its rights, which she can't.
3. Merge the first. The agent now waits for its rights, and says whom it waits for.
4. Switch to **Sam**, the security owner. Read what the request would allow, and approve it.
5. Switch back to Ana and watch the release go live, one step at a time.
6. Choose *Make something go wrong* and take a provider down. The overview shows which agents it reaches.
7. Open *Traces* while it's down: see which step failed, and which agent fell back to another model.
8. Open `service-agent`. Stop it, let it run again, then go back to v1 under *Releases*.

## Add a second Org

*Add an Org* doesn't ask for a trace store yet. The demo's Platform has one Langfuse for all Orgs, and Orgs can't share it. So with a second Org, both say
`SharedProvider`, and neither is `Ready`. Add a provider to the Platform for the new Org, and name it in the Org's `use.traces`.

## Read traces from Langfuse

Needs a Langfuse server, version 4 or newer. Write a file with each Org's project, and keep it out of git:

```yaml
acme: { url: "https://langfuse.example.net", public-key: pk-lf-…, secret-key: sk-lf-… }
```

```sh
uv run src/console/serve.py --langfuse keys.yaml               # only reads
uv run src/console/serve.py --langfuse keys.yaml --send-demo   # also sends the demo's made-up traces there
```

The console needs a key that can read, such as one with Langfuse's permissions *Viewer*. **Never give it the driver's key,** which
[can only send](../../docs/CONTROLLER.md#the-key-for-traces). `--send-demo` also needs one that can send.

Use `--send-demo` only with a project made for it. The keys stay in the server: the browser never gets them, and they're sent only
over https, or to this machine.

- **The list** goes back 7 days. A trace's page has *Open in Langfuse*, for those who may read what was said. They need an account there.
- **What people and tools said** isn't even asked for when the person may not read it, and neither is an error's text shown to them.
- **What agents must send:** OpenTelemetry's GenAI names and a few of our own, listed at the top of `langfuse.py`. Send them with the header
  `x-langfuse-ingestion-version: 4`, or they can take minutes to appear.
- **A request in progress** shows its finished steps. Who asked, and what, comes at its end, when the agent sends that.

## What's simulated and what isn't

| Part | Now | With a real platform |
|---|---|---|
| Checks on a change | Real: the same code as [the schema's checks](../schema/references.py) | The same |
| Changes | Branches and merges in a temporary git repository | Pull requests at a git host. **Not built** |
| Conditions and revisions | `simulator.py` moves them through the steps in [API.md](../../docs/API.md), on a timer | The controller reports them. **Not built** |
| Sign-in | You pick a person from `people.yaml`. **No password** | The identity provider, and roles from its groups. **Not built** |
| Traces | **Made up**, by `traces.py`: no agent runs. Refusals, fallbacks, failures and stops follow the simulated platform; questions, data and times are invented. Or **real**, read [from Langfuse](#read-traces-from-langfuse) | The same reader, with each Org's address and key from its provider and Secret. **Not connected yet** |
| Use and cost | Shown as "not reported" | Needs a driver that reports it |

So don't make it reachable from other machines: anyone who reaches it can be anyone. It listens only on this machine
and refuses requests addressed to any other host name.

The agent's team, the security owner and a Platform admin may stop an agent. Whoever stopped it may let it run again,
and so may the security owner. On a real cluster, [policies/holds.yaml](../../policies/holds.yaml) has the same rule for `kubectl`.

Approvals, Loops' runs, notifications and replacing a model everywhere aren't in this release.

## The files

| File | Does |
|---|---|
| `service.py` | What the console knows: what a change would do, who decides it, why an agent isn't live. Start here |
| `drafts.py` | Works out what a change would be: its errors, its effect, the rights it lacks and who decides. It needs no cluster, and [the assistant](../assistant/README.md) uses it too |
| `setup.py` | The setup steps, and the fields each product needs, from its driver's schema |
| `app.py` | The HTTP API, under `/api`, and its protection |
| `repo.py` | Reads and changes the resources in git, keeping comments and layout |
| `traces.py` | Stands in for the trace store and the agents that fill it |
| `langfuse.py` | Reads traces from Langfuse, and sends the demo's there |
| `simulator.py` | Stands in for Argo CD, the controller and the cluster |
| `seed.py`, `people.yaml` | What the simulation starts with |
| `static/` | The pages: plain JavaScript modules, with nothing to build. `app.js` is the frame, `pages.js` most pages, `map.js` the picture of an Org, `traces.js` what agents did, `setup.js` the setup |
| `static/theme.css`, `logo.svg`, `icon.svg` | The branding: every colour, the typeface and the mark. Change these files to change it. The project's documents show `logo.svg` too |

## Test it

```sh
uv run pytest tests/console
```
