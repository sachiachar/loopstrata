<a href="../../README.md"><img src="../../src/console/static/logo.svg" width="64" alt="Loopstrata"></a>

# The controller with a real Langfuse

This runs the controller's loops with [the driver for Langfuse](../../src/controller/drivers/traces/langfuse/langfuse.go) against a real Langfuse, in containers on your computer.

| Real | Stand-in |
|---|---|
| Langfuse 4.101.0 without a licence, with its stores | The identity provider |
| The API server, with the admission policies and the controller's own rights | The gateways |
| The controller's loops and the driver | The sandboxes |

You need Docker with Compose, Go, and `KUBEBUILDER_ASSETS` ([what that is](../../src/controller/README.md#run-the-tests)). The images need about 4 GB of disk. Run:

```sh
tests/langfuse/run.sh            # PORT=13001 tests/langfuse/run.sh, if 13000 is taken
```

[run.sh](run.sh) opens `127.0.0.1` only, with passwords made for this run. It starts [the test](../../src/controller/drivers/traces/langfuse/try/try_test.go). The test makes an Org first, and then starts Langfuse with the Org's uid in the project's id. It makes the keys as a person does, with the calls of Langfuse's pages. An https server in the test stands in front of Langfuse. At the end, the script removes the containers and their data. It leaves the images. Without the script, `go test` skips this test.

## Results

**This test hasn't passed yet.** On 21 Dec 2026 it stopped before its first check, because the computer's disk was full.

What Langfuse itself does was tried by hand on the same day, with the same version and without the controller. The driver's own tests use a stand-in that answers as Langfuse did then:

| Tried | Result |
|---|---|
| A project with the id `<org>-<uid>` | Langfuse keeps the id, also when its containers are made again |
| A key with the permissions `Application` | It sends a trace. A key with all rights reads that trace 1 to 2 seconds later |
| The `Application` key reads observations, metrics, sessions and scores | 403. The older addresses answer 404 to every key by default, and 403 to this key if they're turned on |
| The `Application` key reads through Langfuse's MCP endpoint | "Access denied" |
| The `Application` key adds a score to a trace that it didn't send | Langfuse takes it |
| A project made by API, without a licence | 403, "not available on your current plan" |
