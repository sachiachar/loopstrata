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
