"""The website's files for search engines and AI tools: they must parse, agree with the page, and link to files that exist."""
import json
import os
import re
import xml.etree.ElementTree as ET

import pytest

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
HOME = "https://loopstrata.org/"
BLOB = "https://github.com/sachiachar/loopstrata/blob/main/"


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
def test_links_to_the_repository_lead_to_files(name):
    paths = re.findall(re.escape(BLOB) + r'([^#")\s]+)', site(name))
    assert paths
    assert [p for p in paths if not os.path.exists(os.path.join(ROOT, p))] == []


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
