# Fixture for internal/forgetest TestFixturesGuard: the demo layer on
# (DEMO_LAYER = "true"), with its calls to action pointed off reliantlabs.io.
# The demo layer opens DEMO_SIGNUP_URL only for an https URL on reliantlabs.io.
# Refused.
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
        OTEL_ENDPOINT = "/_otel"
        DEMO_SIGNUP_URL = "https://evil.example.com/"
    }
}).name
