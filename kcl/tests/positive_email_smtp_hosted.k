"""
Positive test — a hosted workload sends through your own SMTP server
(forge.EmailOnSMTP read by a workload on forge.OnHosted).

  1. the referrer reads the Email's declared values: host, port and TLS as
     literals, the username as declared, the password as the env's managed
     secret;
  2. its spec names the server once per host and port (smtpServers), which
     is what the platform opens SMTP egress for; two Emails on one server
     are one entry;
  3. a workload that reads no EmailOnSMTP, and a non-hosted referrer, carry
     no smtpServers: their spec is what it was;
  4. a hosted Email is not an SMTP server.
"""

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_smtp = forge.EmailOnSMTP {host = "smtp.postmarkapp.com", username = forge.ManagedSecret {name = "SMTP_USERNAME"}, password = forge.ManagedSecret {name = "SMTP_PASSWORD"}}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    emails = [
        forge.Email {name = "mail", domain = "mail.acme.com", runtime = _smtp}
        forge.Email {name = "alerts", domain = "alerts.acme.com", runtime = _smtp}
        forge.Email {name = "receipts", domain = "receipts.acme.com", runtime = forge.EmailOnSMTP {host = "email-smtp.us-east-2.amazonaws.com", port = 465, tls = "implicit", username = "AKIAEXAMPLE", password = forge.ManagedSecret {name = "SES_SMTP_PASSWORD"}}}
        forge.Email {name = "hosted", domain = "notify.acme.com"}
    ]
    workloads = [
        fw.Workload {
            name = "api"
            image = _img
            env = forge.email_env("MAIL", "mail") | forge.email_env("ALERTS", "alerts") | forge.email_env("RECEIPTS", "receipts") | forge.email_env("NOTIFY", "hosted")
            runtime = forge.OnHosted {}
        }
        fw.Workload {name = "plain", image = _img, runtime = forge.OnHosted {}}
        fw.Workload {name = "worker", kind = "worker", image = _img, env = forge.email_env("MAIL", "mail"), runtime = forge.OnCluster {target = _k3d}}
    ]
})

_w = {w.name: w for w in output.workloads}
_env = {e.name: e for e in _w.api.spec.env}

# 1. The declared values.
assert_smtp_host = _env.MAIL_SMTP_HOST.value == "smtp.postmarkapp.com"
assert_smtp_port = _env.MAIL_SMTP_PORT.value == "587"
assert_smtp_tls = _env.MAIL_SMTP_TLS.value == "starttls"
assert_smtp_username = _env.MAIL_SMTP_USERNAME.managedSecret.name == "SMTP_USERNAME"
assert_smtp_password = _env.MAIL_SMTP_PASSWORD.managedSecret.name == "SMTP_PASSWORD"
assert_smtp_literal_username = _env.RECEIPTS_SMTP_USERNAME.value == "AKIAEXAMPLE"

# 2. One entry per server.
assert_smtp_servers = _w.api.spec.smtpServers == [{host = "smtp.postmarkapp.com", port = 587}, {host = "email-smtp.us-east-2.amazonaws.com", port = 465}]

# 3. No reference, or not hosted: no smtpServers.
assert_plain_has_none = "smtpServers" not in _w.plain.spec
assert_cluster_has_none = "smtpServers" not in _w.worker.spec

# 4. The hosted Email keeps its reference.
assert_hosted_ref = _env.NOTIFY_FROM.emailRef == {name = "hosted", key = "from"}
