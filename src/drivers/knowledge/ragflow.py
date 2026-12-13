from model import integer, obj, string

from ..base import API_KEY, describe

# `resource_config` is the schema of a Knowledge's `config`.
DRIVER = describe("RAGFlow", "An open-source knowledge base.", keys=API_KEY, resource_config=obj("A Knowledge's settings.", {
    "method": string("How documents are split.", enum=["naive", "qa", "manual", "paper", "book", "laws", "table"], default="naive"),
    "tokens": integer("Tokens a chunk.", minimum=64, maximum=8192, default=512),
}))
