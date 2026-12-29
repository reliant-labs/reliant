---
name: deploy/email
description: Sending transactional email from a forge app (receipts, notifications, sign-in links) — declare a `forge.Email` sender once in the env's KCL, hand a workload `forge.email_env("MAIL", "mail")` (standard SMTP settings under names that never change between envs), and bind where it is delivered per env — `forge.EmailOnMailpit` in dev (every message caught in a local web UI), `forge.EmailOnSMTP` for a provider you buy (Postmark, SES, Resend, Mailgun, SendGrid), or Reliant Cloud. The managed identity's sign-in mail can share the same sender.
keywords:
  - email
  - send email
  - sending email
  - transactional email
  - smtp
  - mail
  - mailpit
  - sendgrid
  - postmark
  - resend
  - mailgun
---

# Sending email

**Asked to send email from the app? Declare a `forge.Email`; do not hard-code a
provider's SDK key or SMTP settings in config.** The app reads standard SMTP
settings from its environment, the same names in every env, so moving from the
dev mail catcher to a real provider is a KCL change, never a code change.

```kcl
MAIL = forge.Email {name = "mail", domain = "mail.acme.com", from_name = "Acme", from_local = "hello"}

# in the env's Bundle:
emails = [MAIL | {runtime = forge.EmailOnMailpit {}}]
# on the workload that sends:
env = forge.email_env("MAIL", "mail")
```

`forge.email_env("MAIL", "mail")` gives the workload `MAIL_SMTP_HOST`,
`MAIL_SMTP_PORT`, `MAIL_SMTP_TLS`, `MAIL_SMTP_USERNAME`, `MAIL_SMTP_PASSWORD`,
`MAIL_FROM`, `MAIL_FROM_DOMAIN` and `MAIL_API_URL`; any mail library reads
them. `domain` is the From domain, one you own and have set up (SPF, DKIM) with
whoever delivers it; an Email with no `domain` is refused when a workload
references it.

## Where it is delivered: the `runtime`

| Runtime | Use |
|---|---|
| `forge.EmailOnMailpit {}` | dev: the Mailpit `forge env up` runs catches every message in its web UI (port + 7000, printed as `Mail:`); nothing leaves the machine. Host processes only. |
| `forge.EmailOnSMTP {host, username, password}` | any SMTP submission server you buy or run. `password` is a reference (`forge.ManagedSecret`, set from stdin with `forge secret set --env <env> SMTP_PASSWORD`), never a literal; port 587 STARTTLS by default, 465 with `tls = "implicit"`, never 25. |
| `forge.OnHosted {}` (or no runtime) | Reliant Cloud delivers it from a verified sending domain of your org. The deploy is refused, naming the capability, while the control plane does not deliver hosted app mail yet. |

Transactional mail only: what the recipient's own action or account caused,
never newsletters or bulk lists.

## Sign-in mail

The managed identity's magic links, invites and password resets go out through
`email.sender`, which names a `forge.Email` of the same Bundle, so app mail and
identity mail come from one declaration (`deploy/managed-identity`, "Mail is
required").

The schema's full docstrings: `forge.Email`, `forge.EmailOnSMTP` and
`forge.EmailOnMailpit` in forge's KCL; `forge env render <env>` shows what a
declaration lowers to.
