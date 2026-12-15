"""
A frontend in fixture mode reaches nothing live (reliant#3454).

Fixture mode is turned on per env by a frontend's `fixtures` field (forge#2719)
or its two runtime-config keys. It serves the production build of
frontends/web on a sample-data pack: every RPC is answered in the page, and
src/fixtures/outside.ts answers the Supabase sign-in. The build still carries
the real sign-in and API code, so an env that turns fixture mode on must also
leave that code nothing to reach. Pointing one of its origins at a live service
by mistake must be a render error, not a preview that signs in to prod.

inert_frontend refuses a fixture-mode frontend with any origin in its runtime
config (every key ending in _URL, and OTEL_ENDPOINT) that is neither empty nor
a host under `.invalid`. RFC 6761 reserves that TLD so it never resolves. A
WorkloadURL value is refused too, because it names a live workload. A frontend
not in fixture mode is returned unchanged.

THE DEMO LAYER (DEMO_LAYER = "true", frontends/web/src/demoLayer) is the one
exception, and it opens exactly two values:

  - OTEL_ENDPOINT may be exactly "/_otel", the platform's ingest on the page's
    own origin. The public demo records its anonymous visitor's page views,
    tour events and masked replay there (DEMO_TELEMETRY; never a browser that
    sends Do Not Track or Global Privacy Control). It is the only live thing
    the page reaches, and it is same-origin: it names no other host, and
    src/fixtures/outside.ts lets nothing else through. Without the demo key,
    "/_otel" is refused like any other origin.
  - DEMO_SIGNUP_URL may be an https URL on reliantlabs.io or a subdomain of
    it, with no userinfo or port. It is where the layer's calls to action
    lead: a link the visitor follows, never a request the page makes. It is
    accepted with or without the demo key, because the app reads it only
    while the layer is on, and a frontend built with frontend_config_gen
    always carries its default (control-plane's reliant-preview does). Any
    other value is refused like any other origin.

Every other origin key keeps the rule above, demo layer or not.

inert_when_fixtures applies it to every frontend of a bundle. deploy/kcl/preview
renders through it. control-plane, which declares the hosted preview frontend
in its prod env, imports this module (`import reliant.fixtures_guard`) and
applies inert_frontend to that frontend.

Tested both ways by internal/forgetest/fixtures_guard_test.go, over
deploy/kcl/testdata/fixtures_guard_*.k. This file and those fixtures are the
only files outside deploy/kcl/preview that may name the fixture keys, because
they refuse them (internal/forgetest/fixtures_env_test.go).
"""
import forge
import regex

# An origin that cannot resolve: http(s), any host under .invalid, an optional
# port and path.
INERT_ORIGIN = r"^https?://([A-Za-z0-9-]+\.)+invalid(:[0-9]+)?(/[^?#\s]*)?$"

# A DEMO_SIGNUP_URL the guard accepts: https, a host that is reliantlabs.io
# or one of its subdomains, an optional path or query. No userinfo, no port.
DEMO_SIGNUP = r"^https://([a-z0-9-]+\.)*reliantlabs\.io([/?][^\s]*)?$"

# The same-origin ingest the demo layer may send its telemetry to.
DEMO_OTEL = "/_otel"

# The runtime-config keys that name somewhere the page may send a request.
is_origin_key = lambda k: str -> bool {
    k.endswith("_URL") or k == "OTEL_ENDPOINT"
}

# True when the frontend turns fixture mode on: forge's field, or the key
# set by hand.
fixtures_on = lambda f: forge.Frontend -> bool {
    _rc = f.runtime_config or {}
    _key = _rc.FIXTURES_SCENARIO if "FIXTURES_SCENARIO" in _rc else ""
    bool(f.fixtures) or (typeof(_key) == "str" and _key.strip() != "")
}

# True when the frontend turns the public demo layer on.
demo_layer_on = lambda f: forge.Frontend -> bool {
    _rc = f.runtime_config or {}
    _key = _rc.DEMO_LAYER if "DEMO_LAYER" in _rc else ""
    _key == "true"
}

# True when value v of origin key k reaches nothing live: empty, a host under
# .invalid, or one of the demo layer's two exceptions (module docstring).
inert_value = lambda k: str, v, demo: bool -> bool {
    typeof(v) == "str" and (v == "" or bool(regex.match(v, INERT_ORIGIN)) \
        or (k == "OTEL_ENDPOINT" and demo and v == DEMO_OTEL) \
        or (k == "DEMO_SIGNUP_URL" and bool(regex.match(v, DEMO_SIGNUP))))
}

# The origin keys of f whose values could reach a live service.
live_origins = lambda f: forge.Frontend -> [str] {
    _rc = f.runtime_config or {}
    _demo = demo_layer_on(f)
    sorted([k for k, v in _rc if is_origin_key(k) and not inert_value(k, v, _demo)])
}

inert_frontend = lambda f: forge.Frontend -> forge.Frontend {
    _live = live_origins(f) if fixtures_on(f) else []
    assert not _live, \
        "frontend ${f.name} serves a fixture pack, but its runtime config points ${_live} at a live origin. " \
        "A fixture-mode env keeps the production build's sign-in and API code, so every origin must be empty or a host under .invalid " \
        "(with DEMO_LAYER = \"true\": OTEL_ENDPOINT may also be \"/_otel\"; DEMO_SIGNUP_URL may be an https URL on reliantlabs.io) " \
        "(reliant deploy/kcl/fixtures_guard.k)."
    f
}

inert_when_fixtures = lambda b: forge.Bundle -> forge.Bundle {
    _checked = [inert_frontend(f) for f in (b.frontends or [])]
    b
}
