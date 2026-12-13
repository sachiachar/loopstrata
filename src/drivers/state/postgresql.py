from model import duration, obj

from ..base import describe

DRIVER = describe("PostgreSQL", "A database of your own.", url=False, keys=[["url"]], keys_note="the connection string", config=obj("Its settings.", {
    "retain": duration("How long finished runs and decisions are kept.", default="8760h"),
}))
