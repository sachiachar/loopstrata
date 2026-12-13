from ..base import API_KEY, describe

# `auth` is how it's signed in to.
DRIVER = describe("Anthropic", "The Claude models, at Anthropic's API.", url=False, auth="api-key", keys=API_KEY)
