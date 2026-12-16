from model import integer, obj, string

from ..base import API_KEY, describe

# `resource_config` is the schema of a Knowledge's `config`.
DRIVER = describe("RAGFlow", "An open-source knowledge base.", keys=API_KEY, resource_config=obj("A Knowledge's settings.", {
    "method": string("How documents are split: RAGFlow's built-in parsers, by its names.",
                     enum=["general", "qa", "manual", "paper", "book", "laws", "table"], default="general"),
    # No default here: it would be added to the other methods too, and the rule would refuse them.
    "tokens": integer("Tokens a chunk, with the method `general`; 512 if not given.", minimum=64, maximum=8192),
}, rules=[
    ("!has(self.tokens) || self.method == 'general'", "tokens is only for the method general: RAGFlow's others split by the document's structure"),
]))
