"""genai.change_attrs: the forge.change.* attributes of a call made under a
Forge Change (a prompt shipped as a Change)."""

from reliant_forge import genai


def test_change_attrs_names_key_variant_and_run():
    assert genai.change_attrs("support-system-prompt", "v4", "run-7") == {
        genai.ATTR_CHANGE_KEY: "support-system-prompt",
        genai.ATTR_CHANGE_VARIANT: "v4",
        genai.ATTR_CHANGE_RUN: "run-7",
    }


def test_change_attrs_leaves_out_empty_values():
    assert genai.change_attrs("k", "v") == {"forge.change.key": "k", "forge.change.variant": "v"}
    assert genai.change_attrs("k", None, "") == {"forge.change.key": "k"}
