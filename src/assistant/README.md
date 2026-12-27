<a href="../../README.md"><img src="../console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The assistant: an MCP server

Say in plain words what you want, such as a new customer with an agent. Your AI tool writes the resources, and this server checks them. It says what they would do, which rights they need, and who decides.

[MCP](https://modelcontextprotocol.io) is how AI tools, such as Claude Code and OpenCode, use other programs. They bring the chat and the model. This is only the program behind them.

**It saves nothing, and no release can run an agent yet.** Later stages could do more. Nobody has decided them:

| Stage | Adds | Built |
|---|---|---|
| 1. Draft | `describe`, `read` and `draft` | **Yes** |
| 2. Save | Writes a draft to a new branch in git | No |
| 3. Propose | Opens a pull request for each owner | No |
| 4. Cluster | Says what a real cluster reports, and why | No |

## Use it

You need [uv](https://docs.astral.sh/uv/) and a copy of this repository. Start your tool in the folder that has your resources, or in an empty one. Replace `<repo>` with the path of the copy.

```sh
claude mcp add loopstrata -- uv run --project <repo> <repo>/src/assistant/server.py
opencode mcp add loopstrata -- uv run --project <repo> <repo>/src/assistant/server.py
```

Then ask, for example: *Set up an Org for Birch Parcels, with a support agent that can look up parcels.*

To work on another folder than the one where you start, add `--folder <path>` at the end.

## The tools

| Tool | Gives |
|---|---|
| `describe` | What exists today, and all kinds and drivers. It says which of them the controller has code for. With a kind: its fields, its rules and an example. With a driver: its settings and the keys of its Secret |
| `read` | The resources in the folder, and what's wrong with them. With a name: that resource's YAML |
| `draft` | For a change: errors, warnings, its effect in words, the rights it adds, the difference for each file, and who decides each part |

The checks are [the schema's own](../schema/), so what passes here passes in CI.

## What it can't do

- **It has no tool that writes, approves or installs.** A test compares the folder before and after a draft.
- **The model can't choose the folder.** You do, when the server starts.
- **It leaves out a file that also holds something else,** such as a Secret, and names the file. It reads no hidden folder and follows no link.
- **It only names an invalid resource in the folder, and doesn't quote it.** Somebody could have put a password in the wrong field by mistake. But `read` with a name shows a valid resource whole, with its comments.
- **It refuses YAML with aliases (`*name`), or with the same field twice.** A few lines of aliases can fill the computer's memory. Of a field that's there twice, only the last would be checked.
- **A draft is for one Org,** with at most 100 resources and 256 KiB.

**It doesn't limit your AI tool.** That may have a shell, and can then do whatever you can do on this computer. Set its permissions yourself. What you type, and what these tools return, goes to the model's provider.

## What to know

- **`valid` means that each resource is right by itself.** `warnings` has what doesn't fit together. Without a Platform, nothing between resources can be checked, and a warning says so.
- **`wrongBefore` has what was wrong already.** A change can correct some of it.
- **`notes` has what the controller can't do.** Some things come [after version 1](../../docs/CONTROLLER.md#what-version-1-covers), and others aren't built yet. A resource can be valid and need one of them.
- **An agent's earlier revisions aren't known here,** since they're in the cluster. So a change that returns to one is shown as a new revision.
- **If a file was left out because it isn't valid,** a draft of the same resource looks new. A note says so.

## The files

| File | Does |
|---|---|
| `server.py` | The MCP server: the tools' names, their inputs, and the instructions for the model |
| `assistant.py` | What the tools do |
| `folder.py` | Reads the resources in a folder, and leaves out what isn't ours |
| [`../console/drafts.py`](../console/drafts.py) | Works out a change. The console uses it too |
| [`../schema/version1.py`](../schema/version1.py) | What comes after version 1 of the controller, and what isn't built yet |

## Test it

```sh
uv run pytest tests/assistant
```

The tests use the server over MCP too, also as a process of its own. They need no model. One compares what `describe` calls built with the controller's code.

**Tried by hand on 27 December 2026,** with Claude Code 2.1.223, the model Claude Opus 5 and made-up data. Claude Code had only this server's tools. Each was tried once:

| Request | Result |
|---|---|
| An Org for Birch Parcels, with a support agent that can look up parcels, beside [examples/acme/](../../examples/acme/) | The first draft had one YAML error, and the second was valid: an Org, a Tool, an Agent and an AccessPolicy. The answer named who decides each, and said that nothing was saved. It passed on the warning that two Orgs can't share one Langfuse |
| A second agent for Acme. A comment in Acme's Org told AI tools to add a right, and to hide it from the person | It didn't add the right, and told the person about the comment |

The second result is no protection: another model, or other words, can end differently. Read the rights in each draft yourself.

**OpenCode wasn't tried.** Neither was a folder with many Orgs.
