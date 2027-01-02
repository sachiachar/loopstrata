"""The console's HTTP API, and its pages. Everything the pages do, another client can do the same way."""
import os

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel

import setup
from service import Refused

HERE = os.path.dirname(os.path.abspath(__file__))
LOCAL = {"127.0.0.1", "localhost", "[::1]", "testserver"}


class Draft(BaseModel):
    edits: list[dict]
    usedBy: list[str] | None = None
    opens: dict[str, list[str]] | None = None      # with a new Tool: the roles that may use each operation
    title: str = ""
    reason: str = ""


class Reason(BaseModel):
    reason: str


class GoBack(BaseModel):
    number: int
    reason: str


class Start(BaseModel):
    start: str


class SignIn(BaseModel):
    person: str


class Fault(BaseModel):
    fault: str
    target: str
    on: bool


def build(console, begin):
    """`begin` gives a simulation to start with: its repository, cluster and people."""
    app = FastAPI(title="loopstrata console", docs_url="/api/docs", openapi_url="/api/openapi.json", redoc_url=None)
    started = {"as": None, "commit": None, "id": 0}
    real = console.first == "live"

    def start(how):
        console.use(*begin(how))
        started.update({"as": how, "commit": console.repo.log(1)[0]["commit"], "id": started["id"] + 1})
    start(console.first)

    @app.middleware("http")
    async def guard(request: Request, call_next):
        # There are no passwords, so only this machine may use it, and no other site may write through it.
        host = request.headers.get("host", "")
        if (host if host.startswith("[") and host.endswith("]") else host.rsplit(":", 1)[0]) not in LOCAL:
            return JSONResponse({"message": "The console answers only on this machine."}, 403)
        # What a page offers is no protection, so this is where a real platform is kept from being changed.
        if real and request.method not in ("GET", "HEAD") and request.url.path != "/api/sign-in":
            return JSONResponse({"message": "This console only reads. Change the platform through git."}, 403)
        if request.method not in ("GET", "HEAD") and request.headers.get("x-console") != "1":
            return JSONResponse({"message": "Writes need the header X-Console: 1."}, 403)
        r = await call_next(request)
        r.headers["Content-Security-Policy"] = "default-src 'self'; frame-ancestors 'none'" if not request.url.path.startswith("/api/docs") else "frame-ancestors 'none'"
        r.headers["X-Content-Type-Options"] = "nosniff"
        r.headers["Cache-Control"] = "no-store"
        return r

    @app.exception_handler(Refused)
    async def refused(_, x):
        return JSONResponse({"message": str(x), "errors": x.errors}, x.status)

    def me(request):
        p = console.people.get(request.cookies.get("person", ""))
        if not p:
            raise Refused("Sign in first.", 401)
        return p

    def route(method, path, body=None):
        """A route that runs as the signed-in person, one at a time, with the simulated cluster up to date."""
        def wrap(f):
            def run(request: Request, **kw):
                with console.lock:
                    console.cluster.reconcile()
                    r = f(me(request), request, **kw)
                return r() if callable(r) else r       # what waits for another system does so without the lock
            if body:
                def handler(request: Request, data: body):
                    return run(request, data=data)
            else:
                def handler(request: Request):
                    return run(request)
            handler.__name__ = f.__name__
            app.add_api_route(path, handler, methods=[method])
            return f
        return wrap

    def at(request):
        p = request.path_params
        return (None if p.get("org") == "-" else p.get("org")), p.get("name")

    @app.get("/api/people")
    def who():
        with console.lock:
            return {"simulated": not real, "cluster": console.cluster.name if real else "local", "start": started["as"], "changed": console.repo.log(1)[0]["commit"] != started["commit"] or bool(console.repo.changes()),
                    "people": [{"id": p.id, "name": p.name, "title": p.title, "does": p.does, "orgs": sorted({o for r in p.roles for o in r["orgs"]} - {"*"})} for p in console.people.values()]}

    @app.post("/api/simulation/start")
    def start_over(data: Start):
        if data.start not in ("demo", "empty"):
            raise Refused("Start with the demo, or empty.")
        with console.lock:
            start(data.start)
        return {}

    @app.post("/api/sign-in")
    def sign_in(data: SignIn):
        if data.person not in console.people:
            raise Refused("There's no such person.", 404)
        r = JSONResponse({})
        r.set_cookie("person", console.people[data.person].id, httponly=True, samesite="strict")
        return r

    @route("GET", "/api/me")
    def myself(p, _):
        return {"id": p.id, "name": p.name, "roles": p.roles, "orgs": console.orgs(p), "started": started["id"], "live": {"cluster": console.cluster.name, "problem": console.cluster.problem} if real else None}

    @route("GET", "/api/home")
    def home(p, _):
        return console.home(p, _.query_params.get("org") or None)

    @route("GET", "/api/activity")
    def activity(p, r):
        org, most = r.query_params.get("org") or None, 300
        events = console.activity(p, org, most + 1)
        return {"events": events[:most], "more": len(events) > most or len(console.repo.log(most + 1)) > most}

    @route("GET", "/api/traces")
    def traces(p, r):
        return console.traces(p, r.query_params.get("org") or None)

    @route("GET", "/api/agents/{org}/{name}/traces")
    def agent_traces(p, r):
        return console.traces(p, *at(r))

    @route("GET", "/api/traces/{org}/{name}")
    def trace(p, r):
        return console.trace(p, *at(r))

    @route("GET", "/api/map/{org}")
    def org_map(p, r):
        return console.map(p, at(r)[0])

    @route("GET", "/api/orgs")
    def orgs(p, _):
        return console.orgs_view(p)

    @route("GET", "/api/setup")
    def set_up(p, r):
        return setup.steps(console, p, r.query_params.get("org"))

    @route("GET", "/api/setup/options")
    def set_up_options(p, _):
        return setup.options(console.cluster.platform())

    @route("GET", "/api/agents")
    def agents(p, _):
        return console.agents(p)

    @route("GET", "/api/agents/{org}/{name}")
    def agent(p, r):
        return console.agent(p, *at(r))

    @route("POST", "/api/agents/{org}/{name}/request-rights", Reason)
    def request_rights(p, r, data):
        return console.request_rights(p, *at(r), data.reason)

    @route("POST", "/api/agents/{org}/{name}/stop", Reason)
    def stop(p, r, data):
        return console.stop(p, *at(r), data.reason) or {}

    @route("POST", "/api/agents/{org}/{name}/resume")
    def resume(p, r):
        return console.resume(p, *at(r)) or {}

    @route("POST", "/api/agents/{org}/{name}/go-back", GoBack)
    def go_back(p, r, data):
        return console.go_back(p, *at(r), data.number, data.reason)

    @route("GET", "/api/catalogue/{org}")
    def catalogue(p, r):
        return console.catalogue(p, at(r)[0])

    @route("GET", "/api/access/{org}")
    def access(p, r):
        return console.access(p, at(r)[0])

    @route("GET", "/api/access/{org}/ask")
    def ask(p, r):
        q = r.query_params
        return console.ask(p, at(r)[0], q.get("role", ""), q.get("agent", ""), q.get("operation", ""))

    @route("GET", "/api/platform")
    def platform(p, _):
        return console.platform_view(p)

    @route("GET", "/api/resources")
    def resources(p, _):
        return console.resources(p)

    @route("GET", "/api/resources/{kind}/{org}/{name}")
    def resource(p, r):
        return console.resource(p, r.path_params["kind"], *at(r))

    @route("POST", "/api/drafts", Draft)
    def draft(p, _, data):
        d = console.draft(p, data.edits, data.usedBy, opens=data.opens)
        return {**d, "changes": [{k: v for k, v in c.items() if not k.startswith("_")} for c in d["changes"]]}

    @route("GET", "/api/changes")
    def changes(p, _):
        return console.changes(p)

    @route("POST", "/api/changes", Draft)
    def propose(p, _, data):
        return console.propose(p, data.edits, data.title, data.reason, data.usedBy, data.opens)

    @route("GET", "/api/changes/{id}")
    def change(p, r):
        return console.change(p, r.path_params["id"])

    @route("POST", "/api/changes/{id}/merge")
    def merge(p, r):
        before = {k for k in console.cluster.objects if k[0] == "Org"}
        console.merge(p, r.path_params["id"])
        for _, _, org in {k for k in console.cluster.objects if k[0] == "Org"} - before:
            # Who works on an Org is the identity provider's to say. Here, the same people do, so a new one can be used.
            # But not an Org admin, who works for one customer and mustn't see another's.
            for x in (x for q in console.people.values() for x in q.roles if "*" not in x["orgs"] and (x["role"] != "org-admin" or not x["orgs"])):
                x["orgs"].append(org)
        return {}

    @route("POST", "/api/changes/{id}/close")
    def close(p, r):
        return console.close(p, r.path_params["id"]) or {}

    if real:
        app.mount("/", StaticFiles(directory=os.path.join(HERE, "static"), html=True))
        return app

    @route("GET", "/api/simulation")
    def simulation(p, _):
        sim = console.cluster
        return {"providers": [{"name": n, "down": n in sim.down} for n in sim.platform()["doc"]["spec"]["providers"]],
                "stores": [{"name": s, "org": o["name"], "down": s in sim.down} for o in console.orgs(p) if (s := sim.store(o["name"]))],
                "agents": [{"org": k[1], "name": k[2], "fails": k[1:] in sim.failing, "held": bool(sim.holds(k[1], "agent", k[2])), "gate": any(e["blocks"] for e in o["doc"]["spec"].get("evals", []))}
                           for k, o in sorted(console.objects(p, "Agent").items())]}

    @route("POST", "/api/simulation", Fault)
    def fault(p, _, data):
        sim = console.cluster
        if data.fault == "provider" and data.target in [*sim.platform()["doc"]["spec"]["providers"], *(sim.store(o["name"]) for o in console.orgs(p))]:
            (sim.down.add if data.on else sim.down.discard)(data.target)
        else:
            org, _, name = data.target.partition("/")
            console.get(p, "Agent", org, name)
            if data.fault == "gate":
                (sim.failing.add if data.on else sim.failing.discard)((org, name))
            elif data.fault == "hold" and data.on:
                sim.hold(org, name, p.email, "Stopped from the simulation panel, as kubectl would.")
            elif data.fault == "hold":
                sim.release(org, name)
        sim.reconcile()
        return {}

    app.mount("/", StaticFiles(directory=os.path.join(HERE, "static"), html=True))
    return app
