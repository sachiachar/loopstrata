from model import mapping, obj, string

from ..base import describe

# It only sends: no projects to keep, nothing to read back.
DRIVER = describe("Any OpenTelemetry store", "Traces are sent over HTTP, and not read back.", read_api=None, keys_note="any: each key is a header, and its value that header's",
                  config=obj("Its settings. Each key of the credential's Secret is a header too.", {
                      "headers": mapping(string("The value."), "Headers that aren't secret, such as a project's name."),
                  }))
