"""Isolated regression tests; no running stack, credentials or Forge invocation."""

import contextlib
import copy
import http.cookiejar
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import types
import unittest
from unittest import mock


# Hashing is not under test here. Keep these orchestration tests stdlib-only;
# the live rehearsal still uses bcrypt and exercises the real importer/broker.
spec = importlib.util.spec_from_file_location(
    "rehearsal", Path(__file__).with_name("identity-import-rehearsal.py"))
rehearsal = importlib.util.module_from_spec(spec)
with mock.patch.dict("sys.modules", {"bcrypt": types.SimpleNamespace(
        hashpw=lambda password, salt: b"fake-hash:" + password,
        gensalt=lambda **kw: b"salt")}):
    spec.loader.exec_module(rehearsal)


class RehearsalTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        (self.root / ".git").write_text("gitdir: disposable-worktree\n")
        self.identity = self.root / ".forge/identity/identity.json"
        self.identity.parent.mkdir(parents=True)
        self.base = "http://127.0.0.1:18000"
        self.issuer = "http://localhost:18001"
        self.identity.write_text(json.dumps({"issuer": self.issuer}))
        self.env = {"PUBLIC_URL": self.base, "JWT_ISSUER": self.issuer,
                    "RELIANT_ENV": "dev"}
        patcher = mock.patch.object(rehearsal, "ROOT", self.root)
        patcher.start()
        self.addCleanup(patcher.stop)

    def config(self):
        return {"workloads": [{"env": copy.deepcopy(self.env)}]}

    def test_valid_worktree(self):
        with mock.patch.object(rehearsal, "forge_json", return_value=self.config()) as forge:
            self.assertEqual(rehearsal.local_api(), (self.base, self.issuer))
        forge.assert_called_once_with(
            "running dev stack", "env", "config", "dev", "--json",
            "--workload", "reliant-api-server")

    def test_unsafe_targets_refused_before_import_or_http(self):
        cases = [
            ("mismatched issuer", {"JWT_ISSUER": "http://localhost:18002"}),
            ("remote API", {"PUBLIC_URL": "http://example.test:18000"}),
            ("remote issuer", {"JWT_ISSUER": "http://example.test:18001"}),
            ("HTTPS API", {"PUBLIC_URL": "https://localhost:18000"}),
            ("control plane", {"RELIANT_CONTROL_PLANE_URL": "http://localhost:18003"}),
            ("nondev", {"RELIANT_ENV": "prod"}),
            ("missing identity", {}),
            ("wrong worktree", {}),
        ]
        for name, changes in cases:
            with self.subTest(name=name):
                env = {**self.env, **changes}
                # Match even a remote issuer in the local state: locality must be
                # checked independently of issuer equality.
                self.identity.write_text(json.dumps({"issuer": env["JWT_ISSUER"]
                                                     if name == "remote issuer" else self.issuer}))
                if name == "missing identity":
                    self.identity.unlink()
                git = self.root / ".git"
                if name == "wrong worktree":
                    git.unlink()
                    git.mkdir()
                with mock.patch.object(rehearsal, "forge_json", return_value={
                        "workloads": [{"env": env}]}) as forge, \
                        mock.patch.object(rehearsal, "import_one") as importer, \
                        mock.patch.object(rehearsal, "request") as request:
                    with self.assertRaises(rehearsal.RehearsalError):
                        rehearsal.rehearse()
                    importer.assert_not_called()
                    request.assert_not_called()
                    self.assertTrue(all(call.args[1:3] == ("env", "config")
                                        for call in forge.call_args_list))
                if name == "wrong worktree":
                    git.rmdir()
                    git.write_text("gitdir: disposable-worktree\n")

    def test_every_import_has_exact_issuer_guard(self):
        for dry, outcome in [(True, "created"), (False, "created"), (False, "unchanged")]:
            with self.subTest(dry=dry, outcome=outcome):
                result = {"dryRun": dry, "rows": 1, "attempted": 1,
                          "totals": {outcome: 1},
                          "results": [{"id": "source-subject", "outcome": outcome}]}
                with mock.patch.object(rehearsal, "forge_json", return_value=result) as forge:
                    rehearsal.import_one(Path("synthetic.jsonl"), self.issuer,
                                         "source-subject", outcome, dry=dry)
                expected = ["synthetic import", "cloud", "identity", "import", "dev",
                            "--expect-host-issuer", self.issuer, "--file", "synthetic.jsonl", "--json"]
                if dry:
                    expected.append("--dry-run")
                forge.assert_called_once_with(*expected)

    def run_flow(self, fault=None):
        accounts = {}
        events = []
        jar = http.cookiejar.CookieJar()
        authenticated = False

        def forge(label, *args):
            if args[:2] == ("env", "config"):
                return self.config()
            self.assertEqual(args[:4], ("cloud", "identity", "import", "dev"))
            self.assertEqual(args[args.index("--expect-host-issuer") + 1], self.issuer)
            row = json.loads(Path(args[args.index("--file") + 1]).read_text())
            dry = "--dry-run" in args
            outcome = "unchanged" if row["email"] in accounts else "created"
            events.append(("import", dry, outcome))
            if not dry or fault == "dry-run writes":
                accounts[row["email"]] = row
            return {"dryRun": dry, "rows": 1, "attempted": 1, "totals": {outcome: 1},
                    "results": [{"id": row["id"], "outcome": outcome}]}

        def request(client, base, path, body=None):
            nonlocal authenticated
            self.assertEqual(base, self.base)
            events.append(path)
            if path == "/auth/login":
                self.assertTrue(body["password"].startswith("Aa1!"))
                account = accounts.get(body["email"])
                authenticated = account is not None and account["password_hash"] == (
                    "fake-hash:" + body["password"])
                if authenticated:
                    jar.set_cookie(http.cookiejar.Cookie(
                        0, "reliant_session", "fs_synthetic", None, False,
                        "127.0.0.1", False, False, "/", True, False, None,
                        True, None, None, {}))
                return (200 if authenticated else 401), {}
            if path == "/auth/session":
                subject = next(iter(accounts.values()))["id"] if authenticated else None
                return 200, {"authenticated": authenticated,
                             "subject": "wrong-subject" if fault == "subject changed" else subject}
            if path == "/auth/logout":
                jar.clear()
                return 200, {}
            self.assertEqual(path, "/reliant.v1.ChatService/ListChats")
            self.assertTrue(authenticated)
            self.assertTrue(any(cookie.name == "reliant_session" for cookie in jar))
            self.assertTrue(any(isinstance(handler, rehearsal.urllib.request.HTTPCookieProcessor)
                                and handler.cookiejar is jar for handler in client.handlers))
            return (401 if fault == "RPC rejected" else 200), {}

        with mock.patch.object(rehearsal, "forge_json", side_effect=forge), \
                mock.patch.object(rehearsal, "request", side_effect=request), \
                mock.patch.object(rehearsal.http.cookiejar, "CookieJar", return_value=jar), \
                contextlib.redirect_stdout(io.StringIO()):
            rehearsal.rehearse()
        return events, jar

    def test_dry_run_apply_subject_and_authenticated_rpc(self):
        events, jar = self.run_flow()
        self.assertEqual(events, [
            "/auth/session", ("import", True, "created"), "/auth/login",
            ("import", False, "created"), ("import", False, "unchanged"),
            "/auth/login", "/auth/session", "/reliant.v1.ChatService/ListChats",
            "/auth/logout"])
        self.assertEqual(list(jar), [])

    def test_rehearsal_detects_broken_auth_contracts(self):
        for fault, message in [
            ("dry-run writes", "dry run should not create"),
            ("subject changed", "preserve the source subject"),
            ("RPC rejected", "authenticated RPC"),
        ]:
            with self.subTest(fault=fault):
                with self.assertRaisesRegex(rehearsal.RehearsalError, message):
                    self.run_flow(fault)


if __name__ == "__main__":
    unittest.main()
