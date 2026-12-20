"""
Supabase as a forge.OnExternal preset: forge records, promotes and gates the
release; the Supabase CLI ships it.

    import forge
    import forge.platforms.supabase

    edge = fw.Workload {
        name = "edge-functions"
        kind = "service"
        build = forge.ShellBuild {
            cmd = "deno task check && tar czf dist/functions.tgz supabase/functions"
            outputs = [forge.BuildOutput {path = "dist/functions.tgz", version_cmd = ["git", "rev-parse", "--short", "HEAD"]}]
        }
    }
    # deploy/kcl/prod/main.k
    wl.edge | {runtime = supabase.Functions {project_ref = "abcdefghijklmnopqrst"}}

`supabase.Functions` IS a forge.OnExternal: every OnExternal field (`status`,
`health`, `env`, `working_dir`, `timeout`, ...) can be set beside its own, and
`deploy` can be replaced outright. The CLI reads SUPABASE_ACCESS_TOKEN from the
inherited environment (set it in CI, never in `env`, which is literal KCL).

The default deploy confirms with `--yes` (a hook has no terminal, and Supabase
CLI 3 refuses an unconfirmed hosted change), and names the project with
`--remote=<ref>` when the installed CLI knows it (CLI 3), else `--project-ref`
(CLI 2).

The default deploy requires Python 3.9+ and the release's integrity-verified
FORGE_ARTIFACT_FILE: a gzip tar bundle containing `supabase/functions` (and any
config or imports it needs). It rechecks the bytes, extracts only regular files
and directories into a temporary directory, and deploys there, never from the
checkout. Missing or mismatched bundles fail before invoking Supabase.

No `status` is set: Supabase versions each function itself and reports
nothing forge's release can be compared with, so `forge env verify` reports
the workload unverified rather than guessing. A project that stamps its build
into a function can add a `status` that prints {"version": ...}
(`deploy/external`).

Database migrations are not this preset's: `supabase db push` is a deploy
step of its own, ordered before the workloads that need it.
"""
import regex
import forge

schema Functions(forge.OnExternal):
    """Deploys Supabase Edge Functions with `supabase functions deploy`."""
    # The project's ref: the subdomain of <ref>.supabase.co.
    project_ref: str
    # The functions to deploy; empty deploys every function in the project's
    # supabase/functions directory.
    functions: [str] = []
    # The relative directory in the release bundle that holds `supabase/`;
    # "" is the bundle root, never the checkout.
    workdir: str = ""
    # Bundle through the Management API instead of Docker, so a CI runner
    # needs no Docker daemon.
    use_api: bool = True
    # Delete functions the project has that the release bundle does not.
    prune: bool = False

    deploy = ["python3", "-c", r"""
import hashlib
import io
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile

artifact = os.environ.get("FORGE_ARTIFACT_FILE", "")
if not artifact:
    sys.exit("Supabase deploy requires the integrity-verified release bundle (FORGE_ARTIFACT_FILE)")
data = Path(artifact).read_bytes()
if "sha256:" + hashlib.sha256(data).hexdigest() != os.environ.get("FORGE_ARTIFACT_INTEGRITY"):
    sys.exit("Supabase release bundle integrity mismatch")
with tempfile.TemporaryDirectory(prefix="forge-supabase-") as directory:
    root = Path(directory).resolve()
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as bundle:
        members = bundle.getmembers()
        for member in members:
            target = (root / member.name).resolve()
            if not target.is_relative_to(root) or not (member.isfile() or member.isdir()):
                sys.exit("Unsafe path or entry in Supabase release bundle: " + member.name)
        bundle.extractall(root, members=members)
    workdir = (root / sys.argv[1]).resolve()
    if not workdir.is_relative_to(root) or not (workdir / "supabase/functions").is_dir():
        sys.exit("Supabase release bundle must contain supabase/functions under workdir")
    args = sys.argv[2:]
    # Supabase CLI 3 names the target --remote=<ref> (--project-ref is
    # deprecated, removed in 4); CLI 2 knows only --project-ref.
    usage = subprocess.run(["supabase", "functions", "deploy", "--help"], cwd=workdir, capture_output=True, text=True).stdout
    if "--remote" in usage and "--project-ref" in args:
        at = args.index("--project-ref")
        args[at:at + 2] = ["--remote=" + args[at + 1]]
    # A hook has no terminal, and CLI 3 refuses an unconfirmed hosted change
    # ("Re-run with --yes"); CLI 2 accepts the flag too.
    if "--yes" not in args:
        args.append("--yes")
    result = subprocess.run(["supabase", "functions", "deploy"] + args + ["--workdir", str(workdir)], cwd=workdir)
    sys.exit(result.returncode)
""", workdir] + functions + ["--project-ref", project_ref] \
        + (["--use-api"] if use_api else []) \
        + (["--prune"] if prune else [])

    check:
        regex.match(project_ref, r"^[a-z0-9]+$"), \
            "supabase.Functions.project_ref '${project_ref}' is not a project ref: the lowercase id in <ref>.supabase.co"
        all f in functions { regex.match(f, r"^[A-Za-z0-9_-]+$") }, \
            "supabase.Functions.functions names ${[f for f in functions if not regex.match(f, r'^[A-Za-z0-9_-]+$')]}: a function is a directory name under supabase/functions"
