"""The constants are attrs.go's, name for name and value for value
(pkg/observe/genai/testdata/attrs.json is generated from it)."""

from __future__ import annotations

from reliant_forge import genai
from reliant_forge.genai import _attrs

from .conftest import load

CONTRACT = load("attrs.json")


def test_every_go_constant_is_here_with_its_value():
    for entry in CONTRACT:
        assert hasattr(genai, entry["name"]), f"{entry['go']} ({entry['value']}) is missing as {entry['name']}"
        assert getattr(genai, entry["name"]) == entry["value"], entry["go"]


def test_nothing_here_that_go_lacks():
    names = {e["name"] for e in CONTRACT}
    extra = [n for n in dir(_attrs) if n.isupper() and n not in names]
    assert extra == [], f"constants with no attrs.go counterpart: {extra}"
