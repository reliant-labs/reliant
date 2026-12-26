"""
Vercel as a forge.OnExternal preset: forge records the release's prebuilt
Build Output API directory as one file and `vercel deploy --prebuilt` ships
exactly those bytes, never a rebuild.

    import forge
    import forge.platforms.vercel

    web = fw.Workload {
        name = "web"
        kind = "tool"
        build = forge.ShellBuild {
            cwd = "frontends/web"
            cmd = "vercel pull --yes --environment=production && vercel build --prod && tar czf vercel-output.tgz .vercel/output"
            outputs = [forge.BuildOutput {path = "vercel-output.tgz", version_cmd = ["git", "rev-parse", "--short", "HEAD"]}]
        }
    }
    # deploy/kcl/prod/main.k
    wl.web | {runtime = vercel.Project {org_id = "team_AbC123", project_id = "prj_XyZ789"}}

`vercel.Project` IS a forge.OnExternal: every OnExternal field (`status`,
`health`, `env`, `working_dir`, `timeout`, ...) can be set beside its own,
and `deploy` can be replaced outright. The CLI reads VERCEL_TOKEN from the
inherited environment (set it in CI, never in `env`, which is literal KCL).
`org_id` and `project_id` are the orgId and projectId `vercel link` writes to
.vercel/project.json; the deploy hands them to the CLI as VERCEL_ORG_ID and
VERCEL_PROJECT_ID, so nothing is linked.

The default deploy requires Python 3.12+ (or a 3.8-3.11 patch release with
tarfile's `data` filter) and the release's integrity-verified
FORGE_ARTIFACT_FILE: a gzip tar bundle with `.vercel/output` (what
`vercel build` writes) at its root. It rechecks the bytes, extracts them with
the `data` filter (no absolute paths, no links that leave the bundle, no
devices) into a temporary directory and deploys there, never from the
checkout. Missing or mismatched bundles fail before invoking Vercel. Build
for the environment you deploy to (`vercel build --prod` for "production"):
the CLI refuses a prebuilt output built for another one.

No `status` is set: Vercel names a deployment by its own id and URL, which
forge's release cannot be compared with, so `forge env verify` reports the
workload unverified rather than guessing. Rolling back is deploying the
earlier release (`forge env deploy prod <previous release>`, BEHIND in the
plan and bounded by the env's rollback floors), which uploads that release's
output again; it needs that release's bundle (FORGE_ARTIFACT_FILE). `vercel
rollback` stays available outside forge, but the ledger does not see it.

CLI flags checked against Vercel CLI 69.1.0 `--help` and
https://vercel.com/docs/cli/deploy (--prebuilt, --prod, --environment),
https://vercel.com/docs/cli/global-options (VERCEL_TOKEN, VERCEL_ORG_ID,
VERCEL_PROJECT_ID) and https://vercel.com/docs/build-output-api.
"""
import regex
import forge

schema Project(forge.OnExternal):
    """Deploys the release's prebuilt output to a Vercel project with `vercel deploy --prebuilt`."""
    # The team (or personal account) that owns the project: orgId in
    # .vercel/project.json.
    org_id: str
    # The project's id (projectId in .vercel/project.json) or name.
    project_id: str
    # The Vercel environment: "production" (`--prod`), "preview", or a
    # custom environment's name (`--environment`).
    environment: str = "production"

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
    sys.exit("Vercel deploy requires the integrity-verified release bundle (FORGE_ARTIFACT_FILE)")
data = Path(artifact).read_bytes()
if "sha256:" + hashlib.sha256(data).hexdigest() != os.environ.get("FORGE_ARTIFACT_INTEGRITY"):
    sys.exit("Vercel release bundle integrity mismatch")
if not hasattr(tarfile, "data_filter"):
    sys.exit("Vercel deploy requires a Python whose tarfile has the 'data' extraction filter (3.12+, 3.11.4+, 3.10.12+, 3.9.17+ or 3.8.17+)")
with tempfile.TemporaryDirectory(prefix="forge-vercel-") as directory:
    root = Path(directory).resolve()
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as bundle:
        try:
            bundle.extractall(root, filter="data")
        except tarfile.FilterError as error:
            sys.exit("Unsafe entry in Vercel release bundle: " + str(error))
    if not (root / ".vercel/output/config.json").is_file():
        sys.exit("Vercel release bundle must contain .vercel/output (what vercel build writes) at its root")
    env = dict(os.environ, VERCEL_ORG_ID=sys.argv[1], VERCEL_PROJECT_ID=sys.argv[2])
    result = subprocess.run(sys.argv[3:], cwd=root, env=env)
    sys.exit(result.returncode)
""", org_id, project_id, "vercel", "deploy", "--prebuilt"] \
        + (["--prod"] if environment == "production" else ["--environment", environment])

    check:
        regex.match(org_id, r"^[A-Za-z0-9_]+$"), \
            "vercel.Project.org_id '${org_id}' is not a Vercel org id: orgId in .vercel/project.json (team_...)"
        regex.match(project_id, r"^[A-Za-z0-9][A-Za-z0-9._-]*$"), \
            "vercel.Project.project_id '${project_id}' is not a Vercel project id or name: projectId in .vercel/project.json (prj_...)"
        regex.match(environment, r"^[A-Za-z0-9][A-Za-z0-9_-]*$"), \
            "vercel.Project.environment '${environment}' is not a Vercel environment: production, preview or a custom environment's name"
