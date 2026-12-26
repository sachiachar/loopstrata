### Fixed

- agentgateway ended each tool call after 10 seconds, although an agent may wait for minutes. Its driver now sets a limit of 5 minutes, the longest request, for a Tool and for its small gateway. The next deploy replaces each small gateway once, since its file changes.
