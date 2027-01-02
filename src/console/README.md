<a href="../../README.md"><img src="static/logo.svg" width="64" alt="Loopstrata"></a>

# The console

Set up the platform, define agents, follow their releases, stop them, and see who may do what, without knowing
Kubernetes. [CONSOLE.md](../../docs/CONSOLE.md)
says why it works this way and what comes next.

**The platform behind it is simulated, unless you [show a real one](#show-a-real-platform).** The simulation runs no agent and reaches no other
system, unless you connect a [Langfuse](#read-traces-from-langfuse). Its git repository is real, but temporary.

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

1. **Connect the platform** (Priya): sign-in, gateways, models, and extras such as a knowledge base. It asks for the names of
   Secrets, never for a password or key.
2. **Add an Org** (Priya): its name, its users' roles, its limits and its trace store.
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

*Add an Org* asks for a trace store as its last step. It's optional. Two Orgs can't share one: with the same address and Secret, both say
`SharedProvider`, and neither is `Ready`. To add a store later, change `traces` in the Org's YAML.

## Show a real platform

`--live` shows the resources of a real cluster, with their history from git. **It only reads.** The server refuses every request that would change something.

You need `kubectl` with access to the cluster, and git with access to the repository that Argo CD reads.

```sh
uv run src/console/serve.py --live my-cluster --context my-context \
  --repo https://git.example.net/resources.git --folder clusters/my-cluster
```

| Option | Says |
|---|---|
| `--live` | What the pages call the cluster |
| `--context` | The `kubectl` context. Without it, the console uses the current one |
| `--repo`, `--folder`, `--branch` | Where Argo CD reads the resources. The branch is `main` if you don't say |
| `--folder-before` | An earlier name of that folder. Without it, the history starts at the new name |
| `--langfuse` | Each Org's key for its traces, [as below](#read-traces-from-langfuse). Without a key, the page says that it can't see them |

- **It reads the cluster every 5 seconds, and git every 30.** If the cluster doesn't answer, a red line says how old the page is.
- **It uses your own rights,** and runs only `kubectl get` for Loopstrata's kinds. It never asks for a Secret.
- **There is no sign-in.** Everyone who can open a page sees every Org. Don't make it reachable from other machines, unless a sign-in of your own stands in front of it.
- **What people asked stays hidden,** also with a key for Langfuse.
- **Not built:** open pull requests, changes, stopping an agent, and sign-in with roles. The pages for these are left out.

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
over https, to this machine, or to a Service in the same cluster. In place of the two keys, `keys: <folder>` names a folder that has them as files.

- **The list** goes back 7 days. A trace's page has *Open in Langfuse*, for those who may read what was said. They need an account there.
- **What people and tools said** isn't even asked for when the person may not read it, and neither is an error's text shown to them.
- **What agents must send:** OpenTelemetry's GenAI names and a few of our own, listed at the top of `langfuse.py`. Send them with the header
  `x-langfuse-ingestion-version: 4`, or they can take minutes to appear.
- **A request in progress** shows its finished steps. Who asked, and what, comes at its end, when the agent sends that.

## What's simulated and what isn't

This is about the simulation. [A real platform](#show-a-real-platform) is only read.

| Part | Now | With a real platform |
|---|---|---|
| Checks on a change | Real: the same code as [the schema's checks](../schema/references.py) | The same |
| Changes | Branches and merges in a temporary git repository | Pull requests at a git host. **Not built** |
| Conditions and revisions | `simulator.py` moves them through the steps in [API.md](../../docs/API.md), on a timer | The controller reports them, and `--live` reads them |
| Sign-in | You pick a person from `people.yaml`. **No password** | The identity provider, and roles from its groups. **Not built** |
| Traces | **Made up**, by `traces.py`: no agent runs. Refusals, fallbacks, failures and stops follow the simulated platform; questions, data and times are invented. Or **real**, read [from Langfuse](#read-traces-from-langfuse) | The same reader, with each Org's address from its `traces`, and a key that can read. **Not connected yet** |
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
| `cluster.py` | What the console asks of a cluster, simulated or real |
| `live.py` | Reads a real platform: its resources with `kubectl`, and their history from git |
| `simulator.py` | Stands in for Argo CD, the controller and the cluster |
| `seed.py`, `people.yaml` | What the simulation starts with |
| `static/` | The pages: plain JavaScript modules, with nothing to build. `app.js` is the frame, `pages.js` most pages, `ui.js` the pieces they share, `form.js` the forms, `yaml.js` YAML in colour, `map.js` the picture of an Org, `traces.js` what agents did, `setup.js` the setup |
| `static/theme.css`, `logo.svg`, `icon.svg` | The branding: every colour, the typeface and the mark. Change these files to change it. The project's documents show `logo.svg` too |

## Add a page

[Every page fits the window](../../docs/CONSOLE.md#every-page-in-one-window). To keep that:

1. Return `fit: true` with the page's `view`.
2. Give `table` an `id`, or use `paged`, for a list that can get long. It measures how many rows fit.
3. Put `fill` on the box that takes the room that's left, and `scrolls` on a box whose text can be long.
4. Use `panes` for parts that can take turns.

The smallest window for this layout is in two files, `ui.js` and `console.css`. Change both together.

## Test it

```sh
uv run pytest tests/console
```

The tests don't open a browser, so they can't see the layout. After a change to a page, look at it at 1440 by 780 and 1280 by 680 pixels, and on a phone's width.
