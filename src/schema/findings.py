"""What a check found wrong: where, which condition it makes False, and why.

The controller has the same in Go, and tests/fixtures/cases/ keeps the two in step. docs/CONTROLLER.md#the-reasons has every reason.
"""
import dataclasses


@dataclasses.dataclass(frozen=True)
class Finding:
    kind: str
    org: str | None         # the Org it's in; None for a cluster-wide kind, an Org too
    name: str
    condition: str | None   # one of its kind's, in model.CONDITIONS; None if it makes nothing False
    reason: str             # for programs: never changes
    message: str            # for people: it may. It never holds a value from a `config`, or more of an address than its host and port

    @property
    def said(self):
        """The message where no condition stands beside it. Those that don't say it themselves get the condition's name in front."""
        says = self.condition in ("Enforceable", "AuditReady", "Recoverable") or (
            self.kind == "Agent" and self.reason in ("NotGranted", "NoRole", "HostNotAllowed", "OverLimit"))
        return f"not {self.condition}: {self.message}" if says else self.message

    def __str__(self):
        """For CI and the console. It doesn't say which Org a resource is in: `org` does."""
        if self.reason == "NoPlatform":
            return self.message
        # There is one Platform, and one AccessPolicy in an Org.
        label = {"Platform": "Platform", "AccessPolicy": f"AccessPolicy/{self.org}"}.get(self.kind, f"{self.kind}/{self.name}")
        return f"{label}: {self.said}"


def about(doc):
    """Makes the findings about one resource: `say(condition, reason, message)`."""
    m = doc["metadata"]
    return lambda condition, reason, message: Finding(doc["kind"], m.get("namespace"), m["name"], condition, reason, message)
