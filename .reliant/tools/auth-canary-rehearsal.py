#!/usr/bin/env python3
"""Rehearse the managed-identity sign-in swap against the hosted `auth-canary` env.

Synthetic data only: every account is a fresh `.test` address with a random
password, created by this run. Prints verdicts, never credentials, cookies,
tokens or subjects beyond a short prefix.

  python3 .reliant/tools/auth-canary-rehearsal.py <site-url> signup
  python3 .reliant/tools/auth-canary-rehearsal.py <site-url> import
  python3 .reliant/tools/auth-canary-rehearsal.py <site-url> refresh [seconds]
  python3 .reliant/tools/auth-canary-rehearsal.py <site-url> supabase

<site-url> is the canary's https origin; the API is its /_api/@reliant.
`import` drives `forge cloud identity import auth-canary` from this checkout.
`supabase` checks that a nonprod Supabase JWT still authenticates (the
rollback path) using SUPABASE_CANARY_JWT from the environment, never argv.
"""

import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import uuid

ROOT = Path(__file__).resolve().parents[2]
FORGE = ROOT / "scripts/forge.sh"
ENV = "auth-canary"


class Fail(Exception):
    pass


def check(cond, msg):
    if not cond:
        raise Fail(msg)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class Client:
    def __init__(self, api):
        self.api = api
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), NoRedirect(), urllib.request.HTTPCookieProcessor(self.jar))

    def call(self, path, body=None, headers=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.api + path, data=data,
                                     headers={"Content-Type": "application/json", **(headers or {})})
        try:
            with self.opener.open(req, timeout=30) as r:
                raw = r.read(256 * 1024)
                return r.status, json.loads(raw) if raw else {}
        except urllib.error.HTTPError as e:
            raw = e.read(64 * 1024)
            e.close()
            try:
                return e.code, json.loads(raw) if raw else {}
            except ValueError:
                return e.code, {}

    def session_cookie(self):
        return next((c for c in self.jar if c.name.endswith("_session")), None)


def person():
    return f"canary-{uuid.uuid4().hex[:12]}@example.test", "Aa1!" + secrets.token_urlsafe(24)


def signed_in(c, label):
    status, s = c.call("/auth/session")
    check(status == 200 and s.get("authenticated") is True, f"{label}: /auth/session is not signed in ({status})")
    status, _ = c.call("/reliant.v1.ChatService/ListChats", {})
    check(status == 200, f"{label}: the session cookie did not authenticate ListChats ({status})")
    return s


def signup(api):
    c = Client(api)
    status, opts = c.call("/auth/options")
    check(status == 200, f"/auth/options answered {status}")
    print(f"  options: methods={opts.get('methods')} signup={opts.get('signup')} social={[p.get('type') or p.get('id') for p in opts.get('social', [])]}")
    email, pw = person()
    status, _ = c.call("/auth/register", {"email": email, "password": pw, "givenName": "Canary", "familyName": "Signup"})
    check(status in (200, 201), f"register answered {status}")
    ck = c.session_cookie()
    check(ck is not None and ck.value.startswith("fs_") and ck.secure, "no Secure server-side session cookie (fs_…) after register")
    s = signed_in(c, "signup")
    print(f"PASS step1: register -> Secure fs_ session -> ListChats 200 (subject {str(s.get('subject'))[:8]}…)")
    status, _ = c.call("/reliant.v1.ApprovalService/Approve", {"requestId": "no-such-approval"})
    check(status != 403, "a browser session was refused at the approval gate")
    status, _ = c.call("/auth/logout", {})
    check(status == 200, f"logout answered {status}")
    status, _ = c.call("/reliant.v1.ChatService/ListChats", {}, {"Cookie": f"{ck.name}={ck.value}"})
    check(status == 401, f"the session still authenticates after sign-out ({status})")
    print("PASS step1: approval gate admits the cookie session; logout revokes it")


def forge_json(*args):
    r = subprocess.run([FORGE, *args], cwd=ROOT, capture_output=True, text=True, timeout=300)
    check(r.returncode == 0, f"forge {' '.join(args[:4])} exited {r.returncode}: {r.stderr.strip()[-300:]}")
    return json.loads(r.stdout)


def import_rows(path, dry):
    args = ["cloud", "identity", "import", ENV, "--file", str(path), "--json"]
    if dry:
        args.append("--dry-run")
    return forge_json(*args)


def imported(api):
    import bcrypt
    subject = str(uuid.uuid4())
    email, pw = f"import-{subject[:12]}@example.test", "Aa1!" + secrets.token_urlsafe(24)
    row = {"v": 1, "id": subject, "email": email, "email_verified": True,
           "password_hash": bcrypt.hashpw(pw.encode(), bcrypt.gensalt(rounds=10, prefix=b"2b")).decode(),
           "given_name": "Canary", "family_name": "Import"}
    c = Client(api)
    with tempfile.TemporaryDirectory(prefix="canary-import-") as tmp:
        f = Path(tmp) / "synthetic.jsonl"
        f.write_text(json.dumps(row) + "\n")
        r = import_rows(f, True)
        check(r.get("dryRun") is True and r.get("totals") == {"created": 1}, f"dry run totals {r.get('totals')}")
        status, _ = c.call("/auth/login", {"email": email, "password": pw})
        check(status == 401, f"a dry run created an account that signs in ({status})")
        print("PASS step3: dry run predicts one creation and creates nothing")
        r = import_rows(f, False)
        check(r.get("totals") == {"created": 1}, f"apply totals {r.get('totals')}")
        r = import_rows(f, False)
        check(r.get("totals") == {"unchanged": 1}, f"re-apply totals {r.get('totals')}")
        print("PASS step3: apply created 1; re-apply left it unchanged")
    status, _ = c.call("/auth/login", {"email": email, "password": pw})
    check(status == 200, f"sign-in with the original password answered {status}")
    s = signed_in(c, "import")
    check(s.get("subject") == subject, "the session's subject is not the imported id")
    c.call("/auth/logout", {})
    print("PASS step3: original bcrypt password signs in; subject preserved; ListChats 200")


def refresh(api, seconds):
    c = Client(api)
    email, pw = person()
    status, _ = c.call("/auth/register", {"email": email, "password": pw, "givenName": "Canary", "familyName": "Refresh"})
    check(status in (200, 201), f"register answered {status}")
    before = c.call("/auth/session")[1]
    print(f"  holding the session {seconds}s (past the issuer's access-token lifetime)…")
    deadline, n = time.time() + seconds, 0
    while time.time() < deadline:
        time.sleep(min(60, max(1, deadline - time.time())))
        n += 1
        # A rollout of the API (steps 5 and 6 redeploy it) answers 502/503
        # for a moment; that is not the session failing. 401 is.
        for attempt in range(18):
            status, s = c.call("/auth/session")
            if status not in (502, 503, 504):
                break
            time.sleep(10)
        check(status == 200 and s.get("authenticated") is True, f"refresh probe {n}: /auth/session {status}")
        signed_in(c, f"refresh probe {n}")
        print(f"  probe {n}: signed in ({int(deadline - time.time())}s left)", flush=True)
    after = c.call("/auth/session")[1]
    check(after.get("subject") == before.get("subject"), "the subject changed across the refresh")
    c.call("/auth/logout", {})
    print(f"PASS step4: cookie session stayed authenticated for {seconds}s ({n} probes) with no re-sign-in")


def supabase(api):
    tok = os.environ.get("SUPABASE_CANARY_JWT", "")
    check(tok, "set SUPABASE_CANARY_JWT (a nonprod synthetic user's access token) in the environment")
    status, _ = Client(api).call("/reliant.v1.ChatService/ListChats", {}, {"Authorization": "Bearer " + tok})
    check(status == 200, f"a nonprod Supabase JWT answered {status}")
    print("PASS step6: a nonprod Supabase bearer still authenticates (dual validator)")


def main():
    if len(sys.argv) < 3:
        sys.exit(__doc__)
    site, mode = sys.argv[1].rstrip("/"), sys.argv[2]
    check(site.startswith("https://"), "the site must be https")
    api = site + "/_api/@reliant"
    try:
        {"signup": lambda: signup(api),
         "import": lambda: imported(api),
         "refresh": lambda: refresh(api, int(sys.argv[3]) if len(sys.argv) > 3 else 960),
         "supabase": lambda: supabase(api)}[mode]()
    except Fail as e:
        sys.exit(f"FAIL: {e}")
    except KeyError:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
