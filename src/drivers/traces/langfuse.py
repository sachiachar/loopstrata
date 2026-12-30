from model import SAFE_ADDRESS, URL, obj, string

from ..base import describe

# `read_api` is how the store is read back, which an eval framework must know.
# No `org-projects`: only a licence gives Langfuse an API for projects. So each Org has a Langfuse of its own, in its `traces`.
DRIVER = describe("Langfuse", "An open-source trace store. Each Org needs one of its own.", keys=[["public-key", "secret-key"]], read_api="langfuse-v4",
                  keys_note="a key of the Org's project. Either it has the permissions `Application`, which can't read traces, or `url` accepts new traces only, and `checkUrl` is set",
                  config=obj("Its settings.", {
                      "checkUrl": string("Langfuse's own address, for the controller's checks, if the key can read traces. Then `url` is a gateway's, which accepts new traces and refuses all else. "
                                         "It has another host than `url`, and agents can't reach it.", pattern=URL, max_length=2048),
                  }, rules=[(SAFE_ADDRESS[0].replace("self.url", "self.checkUrl"), "checkUrl is https, or http for a Service in the cluster: the key is sent to it")]))
