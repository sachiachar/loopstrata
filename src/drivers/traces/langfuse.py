from ..base import describe

# `read_api` is how the store is read back, which an eval framework must know.
DRIVER = describe("Langfuse", "An open-source trace store, with a project for each Org.", features=["org-projects"], keys=[["public-key", "secret-key"]], read_api="langfuse-v4")
