from ..base import API_KEY, describe

# `auth` is how it's signed in to. `hosts` is where its address is, which the Go driver has.
DRIVER = describe("Anthropic", "The Claude models, at Anthropic's API.", url=False, hosts=["api.anthropic.com"], auth="api-key", keys=API_KEY)
