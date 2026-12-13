from model import DIGEST_IMAGE, QUANTITY, duration, obj, string

from ..base import describe

# A sandbox for each Tool, user, agent and conversation, started by the layer's own code service. `longest` is a run's longest time limit.
# As designed: the code service isn't built.
DRIVER = describe(
    "Substrate", "Generated code in gVisor sandboxes of its own, with your libraries and files kept between calls.", url=False,
    features=["code-sessions", "direct"], languages=["python", "typescript"], longest="15m",
    config=obj("Its settings.", {
        "code": obj("For `use.code`: the sandboxes generated code runs in.", {
            "image": string("What the code runs in, by digest: a copy of the layer's own image with your libraries added. The layer's own if none, which has "
                            "Python with pandas, and Node.js.", pattern=DIGEST_IMAGE),
            "cpu": string("Each sandbox's CPU.", pattern=QUANTITY, default="1"),
            "memory": string("Each sandbox's memory.", pattern=QUANTITY, default="1Gi"),
            "idle": duration("With `keep: session`: suspend a sandbox after this long without a call; the next one wakes it.", default="5m"),
            "retain": duration("With `keep: session`: delete a suspended sandbox, and its files, after this long.", default="24h"),
        }, default={}),
    }))
