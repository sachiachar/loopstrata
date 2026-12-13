from model import URL, obj, string

from ..base import API_KEY, OAUTH, describe

# `auth` is how it's signed in to, unless the provider's `config.auth` says otherwise; its keys depend on that.
DRIVER = describe(
    "Any OpenAI-compatible service", "Anything that speaks OpenAI's API, such as vLLM.",
    auth="api-key", keys_by_auth={"api-key": API_KEY, "oauth": OAUTH, "none": []},
    config=obj("Its settings.", {
        "auth": string("How the gateway signs in: with a fixed key, with a token it gets for itself at `tokenUrl` and renews, or not at all.",
                       enum=["api-key", "oauth", "none"], default="api-key"),
        "tokenUrl": string("`oauth`: where the gateway exchanges the credential for a token.", pattern=URL),
        "scope": string("`oauth`: the scope to ask for, if the service needs one."),
        "audience": string("`oauth`: the audience to ask for, if the service needs one."),
    }, rules=[
        ("(self.auth == 'oauth') == has(self.tokenUrl)", "auth: oauth needs a tokenUrl, and only it has one"),
        ("self.auth == 'oauth' || (!has(self.scope) && !has(self.audience))", "scope and audience are for auth: oauth"),
        ("!has(self.tokenUrl) || self.tokenUrl.startsWith('https://')", "tokenUrl is https: the credential is sent to it"),
    ]))
