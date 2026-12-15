# Fixture for internal/forgetest TestFixturesGuard's accepted demo-layer
# cases. With DEMO_LAYER = "true" a fixture-mode frontend may send its
# telemetry to the same-origin ingest (OTEL_ENDPOINT = "/_otel") and link its
# calls to action to the real app (DEMO_SIGNUP_URL on reliantlabs.io); every
# other origin is still empty or under .invalid. The sign-up link alone, an
# https URL on reliantlabs.io, renders without the demo key too: the app reads
# it only while the layer is on. The refused cases are
# fixtures_guard_refused_demo_*.k.
#
# Not an environment: there is no main.k here, and nothing imports this file.

import forge
import fixtures_guard as fg

_web = forge.Frontend {
    name = "web"
    type = "vite"
    path = "frontends/web"
    image = "web"
    runtime = forge.OnHosted {}
    fixtures = forge.Fixtures {scenario = "shop"}
}

demo = fg.inert_when_fixtures(forge.Bundle {
    project = "reliant"
    env = "preview"
    control_plane = forge.ControlPlane {}
    frontends = [_web | {
        runtime_config = {
            DEMO_LAYER = "true"
            API_URL = "https://api.preview.invalid"
            OTEL_ENDPOINT = "/_otel"
            DEMO_SIGNUP_URL = "https://app.reliantlabs.io/auth"
        }
    }]
}).frontends[0].name

signup_without_demo = fg.inert_when_fixtures(forge.Bundle {
    project = "reliant"
    env = "preview"
    control_plane = forge.ControlPlane {}
    frontends = [_web | {
        runtime_config = {
            API_URL = "https://api.preview.invalid"
            OTEL_ENDPOINT = ""
            DEMO_SIGNUP_URL = "https://reliantlabs.io/?ref=demo"
        }
    }]
}).frontends[0].name
