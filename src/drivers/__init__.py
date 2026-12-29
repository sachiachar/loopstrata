"""The catalogue of drivers: what each says about itself, by module and provider.

    drivers/<module>/<provider>.py        its DRIVER is that provider's description, for that module

They describe the drivers the design is written against, so that `references.py` can check a Platform the way the controller
will. Only parts of some are built. DRIVERS.md has the contract; a driver made elsewhere ships the same description in its own package.

A file put in its module's folder is found by itself, and is named after the driver, with _ for -. A provider that serves
two modules has a file in each, and is one driver: its descriptions are joined.
"""
import importlib
import pathlib

from .base import FEATURES, MODULES, enforces  # noqa: F401  (FEATURES and enforces are for those who import this)


def joined(name, a, b):
    """One driver from its descriptions for two modules, which may add to each other but not disagree."""
    for k in ("title", "url", "keys"):
        if a[k] != b[k]:
            raise ValueError(f"driver {name}: its modules disagree on {k}")
    both = [f"config.{x}" for x in a["config"]["properties"] if x in b["config"]["properties"]] + [k for k in a if k in b and k not in (
        "title", "about", "url", "keys", "parts", "features", "config")]
    if both:
        raise ValueError(f"driver {name}: two modules describe {', '.join(both)}")
    settings = {**a["config"]["properties"], **b["config"]["properties"]}
    config = {**a["config"], **b["config"], "description": "Its settings." if settings else "None.", "properties": settings}
    for k in ("required", "x-kubernetes-validations"):
        if k in a["config"] or k in b["config"]:
            config[k] = a["config"].get(k, []) + b["config"].get(k, [])
    return {**a, **b, "about": f"{a['about']} {b['about']}", "parts": a["parts"] + b["parts"], "features": a["features"] + b["features"], "config": config}


def catalogue():
    """The descriptions as their files have them: by module, then by the driver's name."""
    here, found = pathlib.Path(__file__).parent, {m: {} for m in MODULES}
    for f in sorted(here.glob("*/*.py")):
        module, name = f.parent.name, f.stem.replace("_", "-")
        if module not in MODULES:
            raise ValueError(f"drivers/{module}/{f.name}: {module} is not a module: base.py lists them")
        d = importlib.import_module(f"{__name__}.{module}.{f.stem}").DRIVER
        parts = MODULES[module][0]
        if not set(d["parts"] or parts) <= set(parts):
            raise ValueError(f"drivers/{module}/{f.name}: {module} has only the parts {', '.join(parts)}")
        found[module][name] = {**d, "parts": d["parts"] or parts}
    return found


CATALOGUE = catalogue()
DRIVERS = {}
for _found in CATALOGUE.values():
    for _name, _d in _found.items():
        DRIVERS[_name] = joined(_name, DRIVERS[_name], _d) if _name in DRIVERS else _d


def auth_of(provider):
    """How the model gateway signs in to a model service: its `config.auth`, or the driver's only way."""
    auth = provider.get("config", {}).get("auth")
    return auth if auth and isinstance(auth, str) else DRIVERS.get(provider["driver"], {}).get("auth")


def keys_of(provider):
    """The sets of keys its Secret may hold; empty if it needs no Secret."""
    d = DRIVERS[provider["driver"]]
    return d["keys_by_auth"][auth_of(provider)] if "keys_by_auth" in d else d["keys"]
