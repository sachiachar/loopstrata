from ..base import describe

# `reads` are the trace stores it can read, by their `read_api`, and `model_api` the format it calls models in.
DRIVER = describe("METIS", "Plays customers and grades the conversations from their traces.", url=False, model_api="openai-chat", reads=["langfuse-v4"])
