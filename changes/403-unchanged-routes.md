### Fixed

- The agentgateway driver no longer writes routes that haven't changed, nor policies with limits. So the controller's log says `changed a provider` only when something changes. After the upgrade, each gateway gets its configuration once more.
