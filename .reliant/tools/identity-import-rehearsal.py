#!/usr/bin/env python3
"""Rehearse a synthetic Supabase password-account import into this worktree's dev IdP."""

import http.cookiejar
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import tempfile
import urllib.error
import urllib.request
import uuid

import bcrypt


ROOT = Path(__file__).resolve().parents[2]
FORGE = ROOT / "scripts/forge.sh"
LOOPBACK = re.compile(r"http://(?:localhost|127\.0\.0\.1):[0-9]+")


class RehearsalError(Exception):
    pass


def check(condition, message):
    if not condition:
        raise RehearsalError(message)


def forge_json(label, *args):
    try:
        # Keep the verified loopback identity local even on proxy-configured hosts.
        env = {**os.environ, "NO_PROXY": "localhost,127.0.0.1"}
        result = subprocess.run(
            [FORGE, *args], cwd=ROOT, env=env, capture_output=True, text=True, timeout=120,
        )
    except subprocess.TimeoutExpired:
        raise RehearsalError(f"{label}: Forge timed out") from None
    # Do not print raw command output: only verdicts belong in rehearsal logs.
    check(result.returncode == 0, f"{label}: Forge exited {result.returncode}")
    try:
        return json.loads(result.stdout)
    except ValueError:
        raise RehearsalError(f"{label}: expected Forge JSON output") from None


def local_api():
    check((ROOT / ".git").is_file(), "use a disposable Reliant git worktree")
    config = forge_json("running dev stack", "env", "config", "dev", "--json",
                        "--workload", "reliant-api-server")
    api, = config["workloads"]
    env = api["env"]
    base, issuer = env.get("PUBLIC_URL", ""), env.get("JWT_ISSUER", "")
    local_identity = ROOT / ".forge/identity/identity.json"
    check(local_identity.is_file() and env.get("RELIANT_ENV") == "dev"
          and not env.get("RELIANT_CONTROL_PLANE_URL")
          and LOOPBACK.fullmatch(base) and LOOPBACK.fullmatch(issuer)
          and issuer == json.loads(local_identity.read_text())["issuer"],
          "start this worktree's host-only dev API and identity first")
    return base, issuer


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def request(client, base, path, body=None):
    # No browser proxy or redirects: neither the password nor the session may
    # go anywhere other than the exact loopback API selected above.
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=data, headers={"Content-Type": "application/json"})
    try:
        with client.open(req, timeout=30) as response:
            payload = response.read(64 * 1024)
            return response.status, json.loads(payload) if payload else {}
    except urllib.error.HTTPError as err:
        err.close()
        return err.code, {}


def import_one(path, issuer, subject, outcome, *, dry=False):
    # The CLI checks the exact issuer before any import call and forbids its
    # hosted fallback. Older CLIs reject the flag before reading the fixture.
    args = ["cloud", "identity", "import", "dev", "--expect-host-issuer", issuer,
            "--file", str(path), "--json"]
    if dry:
        args.append("--dry-run")
    result = forge_json("synthetic import", *args)
    check(result.get("dryRun") is dry and result.get("rows") == result.get("attempted") == 1
          and result.get("totals") == {outcome: 1}
          and [(row.get("id"), row.get("outcome")) for row in result["results"]] == [(subject, outcome)],
          f"expected exactly one {outcome} row with the original subject (dry run: {dry})")


def rehearse():
    base, issuer = local_api()
    jar = http.cookiejar.CookieJar()
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect(),
                                         urllib.request.HTTPCookieProcessor(jar))
    status, session = request(client, base, "/auth/session")
    check(status == 200 and session.get("authenticated") is False,
          "the local Reliant login broker is not ready")
    subject = str(uuid.uuid4())
    password = "Aa1!" + secrets.token_urlsafe(24)
    # Synthetic subset of a Supabase auth.users row. This is not an exporter,
    # an input format for real rows, or an exercise of social-link migration.
    source = {
        "id": subject,
        "email": f"import-{subject}@example.test",
        "encrypted_password": bcrypt.hashpw(password.encode(), bcrypt.gensalt(rounds=10, prefix=b"2b")).decode(),
        "email_confirmed_at": "2020-01-01T00:00:00Z",
    }
    login = {"email": source["email"], "password": password}
    with tempfile.TemporaryDirectory(prefix="reliant-synthetic-import-") as tmp:
        fixture = Path(tmp) / "synthetic.jsonl"
        fixture.write_text(json.dumps({
            "v": 1,
            "id": source["id"],
            "email": source["email"],
            "email_verified": source["email_confirmed_at"] is not None,
            "password_hash": source["encrypted_password"],
            "given_name": "Synthetic",
            "family_name": "Import",
        }) + "\n")
        import_one(fixture, issuer, subject, "created", dry=True)
        check(request(client, base, "/auth/login", login)[0] == 401 and not list(jar),
              "dry run should not create an account that can sign in")
        print("PASS: dry-run predicts creation without enabling sign-in")
        import_one(fixture, issuer, subject, "created")
        import_one(fixture, issuer, subject, "unchanged")
        print("PASS: import created one account; re-import left it unchanged")

    check(request(client, base, "/auth/login", login)[0] == 200,
          "sign-in with the original synthetic password failed")
    try:
        check(any(cookie.name == "reliant_session" and cookie.value.startswith("fs_") for cookie in jar),
              "broker did not issue a dev server-side session cookie")
        status, session = request(client, base, "/auth/session")
        check(status == 200 and session.get("authenticated") is True and session.get("subject") == subject,
              "broker session did not preserve the source subject")
        check(request(client, base, "/reliant.v1.ChatService/ListChats", {})[0] == 200,
              "Reliant did not admit the session on an authenticated RPC")
        print("PASS: original password, stable subject, and authenticated Reliant RPC")
    finally:
        check(request(client, base, "/auth/logout", {})[0] == 200, "synthetic session logout failed")


if __name__ == "__main__":
    if len(sys.argv) != 1:
        sys.exit("No arguments are accepted. See dev-docs/forge-identity-cutover.md for the local rehearsal.")
    try:
        rehearse()
    except RehearsalError as err:
        sys.exit(f"FAIL: {err}")
    except (OSError, ValueError, KeyError, subprocess.TimeoutExpired):
        sys.exit("FAIL: dev stack or Forge output unavailable; check this worktree's dev logs")
