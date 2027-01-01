"""
Positive test — a forge.Email on forge.OnHosted.

  1. it renders as an env-shape `emails` entry: the ManagedEmail spec the
     hosted provider publishes (fromLocal always, the other fields only when
     set), and an Email that binds no runtime is one too;
  2. a hosted referrer KEEPS the EmailRef: every one of forge.email_env's
     eight keys rides the wire as emailRef {name, key}, which the renderer
     turns into a secretKeyRef on the Secret the platform writes;
  3. a hosted Email with no domain is admitted while no workload reads it
     (identity mail then goes out from the platform's fallback domain);
  4. an Email forge does not deliver (EmailOnSMTP, EmailOnMailpit) is not an
     entry.
"""

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    emails = [
        forge.Email {name = "mail", domain = "mail.acme.com", from_name = "Acme", from_local = "hello", reply_to = "support@acme.com", runtime = forge.OnHosted {}}
        forge.Email {name = "notify", domain = "notify.acme.com"}
        forge.Email {name = "identity"}
        forge.Email {name = "relay", domain = "relay.acme.com", runtime = forge.EmailOnSMTP {host = "smtp.acme.com"}}
    ]
    workloads = [fw.Workload {
        name = "api"
        image = _img
        env = forge.email_env("MAIL", "mail") | {NOTIFY_FROM = forge.EmailRef {name = "notify", key = "from"}}
        runtime = forge.OnHosted {}
    }]
})

_m = {e.name: e for e in output.emails}
_env = {e.name: e for e in output.workloads[0].spec.env}

# 1 + 3 + 4. The env-shape entries.
assert_email_names = [e.name for e in output.emails] == ["mail", "notify", "identity"]
assert_email_runtime = all e in output.emails { e.runtime == "hosted" }
assert_email_spec_full = _m.mail.spec == {"domain": "mail.acme.com", "fromName": "Acme", "fromLocal": "hello", "replyTo": "support@acme.com"}
assert_email_spec_default = _m.notify.spec == {"domain": "notify.acme.com", "fromLocal": "no-reply"}
assert_email_spec_no_domain = _m.identity.spec == {"fromLocal": "no-reply"}

# 2. A hosted referrer keeps the reference, one key per variable.
assert_email_ref_kept = all k in forge.EMAIL_REF_KEYS { _env["MAIL_${k.upper()}"].emailRef == {name = "mail", key = k} }
assert_email_ref_no_literal = all k in forge.EMAIL_REF_KEYS { not _env["MAIL_${k.upper()}"].value }
assert_email_ref_default_sender = _env.NOTIFY_FROM.emailRef == {name = "notify", key = "from"}
