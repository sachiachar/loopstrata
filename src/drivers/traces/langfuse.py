from ..base import describe

# `read_api` is how the store is read back, which an eval framework must know.
# No `org-projects`: only a licence gives Langfuse an API for projects. So each Org has a Langfuse of its own, in its `use.traces`.
DRIVER = describe("Langfuse", "An open-source trace store. Each Org needs one of its own.", keys=[["public-key", "secret-key"]], read_api="langfuse-v4",
                  keys_note="a key of the Org's project with the permissions `Application`, which can't read traces")
