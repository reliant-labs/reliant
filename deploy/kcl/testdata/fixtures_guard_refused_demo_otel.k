# Fixture for internal/forgetest TestFixturesGuard: the demo layer on
# (DEMO_LAYER = "true"), with telemetry sent to an ingest that is not the
# page's own "/_otel". The demo layer opens exactly that one value; any other
# endpoint is a live origin. Refused.
#
# Not an environment: there is no main.k here, and nothing imports this file.

import forge
import fixtures_guard as fg

refused = fg.inert_frontend(forge.Frontend {
    name = "web"
    type = "vite"
    path = "frontends/web"
    image = "web"
    runtime = forge.OnHosted {}
    fixtures = forge.Fixtures {scenario = "shop"}
    runtime_config = {
        DEMO_LAYER = "true"
        API_URL = "https://api.preview.invalid"
        OTEL_ENDPOINT = "https://otel.example.com/_otel"
        DEMO_SIGNUP_URL = "https://app.reliantlabs.io/auth"
    }
}).name
