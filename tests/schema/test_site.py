"""The website's files for search engines and AI tools: they must parse, agree with the page, and link to files that exist."""
import json
import os
import re
import shutil
import subprocess
import xml.etree.ElementTree as ET

import pytest

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
HOME = "https://loopstrata.org/"
REPOSITORY = "github.com/sachiachar/loopstrata"


def site(name):
    with open(os.path.join(ROOT, "site", name), encoding="utf-8") as f:
        return f.read()


def test_the_structured_data_parses_and_names_the_site():
    found = json.loads(re.search(r'<script type="application/ld\+json">(.*?)</script>', site("index.html"), re.S)[1])
    kinds = {d["@type"]: d for d in found["@graph"]}
    assert set(kinds) == {"WebSite", "SoftwareSourceCode"}
    assert (kinds["WebSite"]["name"], kinds["WebSite"]["url"]) == ("Loopstrata", HOME)


def test_the_page_the_sitemap_and_robots_agree_on_the_address():
    assert f'<link rel="canonical" href="{HOME}">' in site("index.html")
    assert [e.text for e in ET.fromstring(site("sitemap.xml").encode()).iter("{http://www.sitemaps.org/schemas/sitemap/0.9}loc")] == [HOME]
    assert f"Sitemap: {HOME}sitemap.xml" in site("robots.txt")


@pytest.mark.parametrize("name", ["index.html", "llms.txt"])
def test_links_to_the_repository_lead_to_files_and_headings_that_exist(name):
    """The repository is public. A link to a file on main breaks when the file moves, and one to the README when a heading changes."""
    text = site(name)
    assert REPOSITORY in text
    paths = re.findall(re.escape(REPOSITORY) + r"/(?:blob|tree)/main/([^\s\"#)]+)", text)
    assert [p for p in paths if not os.path.exists(os.path.join(ROOT, p))] == []
    with open(os.path.join(ROOT, "README.md"), encoding="utf-8") as f:
        headings = {h.lower().replace(" ", "-") for h in re.findall(r"^#+ ([\w ]+)$", f.read(), re.M)}
    assert [a for a in re.findall(re.escape(REPOSITORY) + r"#([\w-]+)", text) if a not in headings] == []


@pytest.mark.parametrize("name", ["index.html", "llms.txt"])
def test_nothing_says_that_the_code_is_private(name):
    assert "code is private" not in site(name)


def test_links_within_the_site_lead_to_a_section():
    page = site("index.html")
    ids = set(re.findall(r'\sid="([^"]+)"', page))
    targets = re.findall(r'href="#([^"]+)"', page) + re.findall(re.escape(HOME) + r"#([\w-]+)", site("llms.txt"))
    assert targets
    assert [t for t in targets if t not in ids] == []


def test_the_page_lists_every_driver_and_says_which_are_begun():
    """Begun are those that the controller starts with. A driver that runs generated code is another one, with the same product."""
    listed = dict(re.findall(r'data-driver="([^"]+)">[^<]+<small>([^<]+)</small>', site("index.html")))
    drivers = os.path.join(ROOT, "src", "drivers")
    known = {f"{module}/{f[:-3]}" for module in os.listdir(drivers) if os.path.isdir(os.path.join(drivers, module))
             for f in os.listdir(os.path.join(drivers, module)) if f.endswith(".py")}
    assert set(listed) == known
    with open(os.path.join(ROOT, "src", "controller", "cmd", "controller", "main.go"), encoding="utf-8") as f:
        begun = {name.replace("-", "_") for name in re.findall(r'^\t\t"([a-z-]+)":\s+\w+\.\w+\(', f.read(), re.M)}
    assert begun
    assert {d for d, state in listed.items() if state == "Driver begun"} == {d for d in known if d.split("/")[1] in begun and not d.startswith("code/")}


def test_the_page_shows_the_releases_of_the_roadmap():
    with open(os.path.join(ROOT, "ROADMAP.md"), encoding="utf-8") as f:
        planned = re.findall(r"^\| \[(\d+\.\d+\.\d+)\]\(#\d+\) \| .* \| (Released|Open|Planned)", f.read(), re.M)
    assert planned
    shown = re.findall(r"<li[^>]*><b>([\d.]+)</b>.*?<em>(Released|Open|Planned)", site("index.html"))
    assert shown == planned


def test_the_pages_own_files_exist():
    names = re.findall(r'(?:src|href)="([^"#/:]+)"', site("index.html"))
    assert "console-overview.jpg" in names
    assert [n for n in names if not os.path.exists(os.path.join(ROOT, "site", n))] == []


@pytest.mark.parametrize("name", ["index.html", "llms.txt"])
def test_no_email_address_is_shown(name):
    """People write with the form. The address that gets the messages is in the host's settings only."""
    assert "mailto:" not in site(name)
    assert re.findall(r"[\w.+-]+@[\w-]+\.[\w.]+", site(name)) == []


def test_the_contact_function_sends_what_is_valid_and_refuses_the_rest():
    node = shutil.which("node")
    if not node:
        pytest.skip("needs Node.js")
    run = subprocess.run([node, os.path.join(ROOT, "tests", "site", "contact.mjs")], capture_output=True, text=True)
    assert run.returncode == 0, run.stderr


def test_the_form_posts_to_the_function():
    assert 'action="/api/contact"' in site("index.html")
    assert os.path.exists(os.path.join(ROOT, "site", "api", "contact.mjs"))
