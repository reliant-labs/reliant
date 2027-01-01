"""
Positive test — version-skew handling and asset retention.

Pins:
  1. Frontend.skew renders with `reload` resolved: declared as written,
     unset "prompt" with the handshake on and "off" without it. A frontend
     that declares none renders no `skew` key (byte-identical to before).
  2. OnHosted.keep_asset_releases renders on a hosted frontend's runtime when
     declared; undeclared, the runtime stays `{type: hosted}`.
  3. OnBucket.keep_asset_releases renders unconditionally, default 2.
  4. Workload.skew renders min_client_release on a service; a workload that
     declares none renders no `skew` key, and skew never reaches the spec.
"""

import forge
import forge.workloads as fw

_hosted = lambda name: str, skew: any, keep: any -> forge.Frontend {
    forge.Frontend {
        name = name
        image = "ghcr.io/acme/" + name
        path = name
        type = "vite"
        skew = skew
        runtime = forge.OnHosted {keep_asset_releases = keep}
    }
}

_api = lambda name: str, skew: any -> any {
    fw.Workload {
        name = name
        image = "ghcr.io/acme/" + name + ":v1"
        skew = skew
        runtime = forge.OnHosted {}
    }
}

_out = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [
        _hosted("nav", forge.FrontendSkew {reload = "navigation", reload_on_chunk_error = False}, 4)
        _hosted("defaults", forge.FrontendSkew {}, None)
        _hosted("quiet", forge.FrontendSkew {handshake = False}, None)
        _hosted("plain", None, None)
    ]
    workloads = [
        _api("api", forge.WorkloadSkew {min_client_release = "4f1c2a9b7d3e"})
        _api("billing", forge.WorkloadSkew {})
        _api("plain-api", None)
    ]
})

_fe = {f.name: f for f in _out.frontends}
_wl = {w.name: w for w in _out.workloads}

assert_nav_reload = _fe.nav.skew.reload == "navigation"
assert_nav_handshake = _fe.nav.skew.handshake == True
assert_nav_chunk_off = _fe.nav.skew.reload_on_chunk_error == False
assert_defaults_prompt = _fe.defaults.skew.reload == "prompt" and _fe.defaults.skew.reload_on_chunk_error == True
assert_quiet_off = _fe.quiet.skew.reload == "off" and _fe.quiet.skew.handshake == False
assert_plain_no_skew = "skew" not in _fe.plain

assert_hosted_keep = _fe.nav.runtime.keep_asset_releases == 4
assert_hosted_keep_absent = _fe.plain.runtime == {"type": "hosted"}

assert_api_floor = _wl.api.skew.min_client_release == "4f1c2a9b7d3e"
assert_billing_no_floor = _wl.billing.skew.min_client_release == None
assert_plain_api_no_skew = "skew" not in _wl["plain-api"]
assert_skew_not_in_spec = all w in _out.workloads { "skew" not in w.spec }

_bucket = forge.render(forge.Bundle {
    project = "fixture"
    frontends = [
        forge.Frontend {name = "web", type = "vite", path = "web", runtime = forge.OnBucket {bucket = "gs://acme-web"}}
        forge.Frontend {name = "docs", type = "vite", path = "docs", runtime = forge.OnBucket {bucket = "gs://acme-docs", keep_releases = 0, keep_asset_releases = 1}}
    ]
})

assert_bucket_keep_assets_default = _bucket.frontends[0].runtime.keep_asset_releases == 2
assert_bucket_keep_assets_one = _bucket.frontends[1].runtime.keep_asset_releases == 1
