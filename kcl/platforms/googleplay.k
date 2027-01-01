"""
Google Play as a forge.OnExternal preset: forge records the app bundle in
the release (a declared output with its versionCode) and uploads exactly
those bytes to a Play track with fastlane's `supply`.

    import forge
    import forge.platforms.googleplay

    android = fw.Workload {
        name = "android-app"
        kind = "tool"
        build = forge.ShellBuild {
            cwd = "android"
            cmd = "./gradlew bundleRelease"
            outputs = [forge.BuildOutput {
                path = "app/build/outputs/bundle/release/app-release.aab"
                version_cmd = ["sh", "-c", "bundletool dump manifest --bundle=\"$FORGE_OUTPUT_FILE\" --xpath=/manifest/@android:versionCode"]
            }]
        }
    }
    # deploy/kcl/prod/main.k
    wl.android | {runtime = googleplay.Upload {package_name = "com.acme.app"}}

The workload has no `image`, so the release identifies it by the versionCode
`version_cmd` printed, and the upload is handed the release's own .aab as
FORGE_ARTIFACT_FILE. A checkout whose .aab is not the release's bytes is
handed no file, and `--aab=` with no path is refused by fastlane before
anything is uploaded, rather than shipping a different build. fastlane reads
the Google credentials from the inherited environment: SUPPLY_JSON_KEY (a
service account JSON file's path), SUPPLY_JSON_KEY_DATA (its contents) or
Application Default Credentials (Workload Identity). Set them in CI, never in
`env`, which is literal KCL.

Only the bundle is uploaded: store listing metadata, changelogs, images and
screenshots are skipped, so the upload never rewrites the listing from a
checkout's fastlane/metadata. The default track is `internal`; promotion
between tracks and review stay in Play Console (or a replaced `deploy`). A
new app that has never been published only takes `release_status = "draft"`.

A staged rollout ships the release to a fraction of users:

    wl.android | {runtime = googleplay.Upload {
        package_name = "com.acme.app"
        track = "production"
        rollout = 0.1          # 10% of users; Play marks the release inProgress
    }}

`rollout` is the user fraction, above 0 and below 1 (0, the default, is a
full release). supply uploads the bundle with `--rollout`, which makes the
release `inProgress` at that fraction. Widening it later (0.1 to 0.5, then
complete) changes no bytes, so it is not a `forge env deploy`: do it in Play
Console, or with `fastlane supply --track production --version_code <code>
--rollout 0.5` (1 completes it). Halting it is Play Console's too. Recovery
from a bad build is a new versionCode, never an older one.

`googleplay.Upload` IS a forge.OnExternal: add a `status` that prints the
track's latest versionCode, {"version": "<versionCode>"}, for
`forge env verify` to compare with the release. Play refuses a versionCode
it has seen, so a build cannot be re-uploaded or rolled back: `irreversible`
says so, and rolling the env back to an earlier release is refused for this
workload before anything is written. Roll the rest of the env back with
`--target`, and ship a newer build of the app.

Flags checked against fastlane 2.242.0 `fastlane supply --help` (and a local
run that stopped at the credentials step), https://docs.fastlane.tools/actions/supply/
and https://github.com/fastlane/fastlane/blob/master/supply/lib/supply/options.rb;
the version_cmd against bundletool's `dump manifest` (--bundle, --xpath),
https://developer.android.com/tools/bundletool.
"""
import regex
import forge

schema Upload(forge.OnExternal):
    """Uploads the release's Android App Bundle to a Google Play track with `fastlane supply`."""
    # The app's package name (applicationId).
    package_name: str
    # The track to upload to: internal, alpha, beta, production, or a
    # custom closed-testing track's name.
    track: str = "internal"
    # The release's status on the track: completed, or draft (required
    # while the app has never been published).
    release_status: str = "completed"
    # A staged rollout's user fraction, above 0 and below 1: the release is
    # uploaded as inProgress to that fraction of users. 0 is a full release.
    rollout: float = 0

    irreversible = "Google Play refuses a versionCode it has seen, so an uploaded build cannot be rolled back"

    deploy = ["fastlane", "supply",
        "--aab=$FORGE_ARTIFACT_FILE",
        "--package_name=" + package_name,
        "--track=" + track,
        "--release_status=" + release_status,
    ] + (["--rollout=" + str(rollout)] if rollout > 0 else []) + [
        "--skip_upload_apk=true",
        "--skip_upload_metadata=true",
        "--skip_upload_changelogs=true",
        "--skip_upload_images=true",
        "--skip_upload_screenshots=true",
    ]

    check:
        regex.match(package_name, r"^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$"), \
            "googleplay.Upload.package_name '${package_name}' is not an Android package name (com.acme.app)"
        regex.match(track, r"^[A-Za-z0-9][A-Za-z0-9:_. -]*$"), \
            "googleplay.Upload.track '${track}' is not a Play track: internal, alpha, beta, production or a custom track's name"
        release_status in ["completed", "draft"], \
            "googleplay.Upload.release_status '${release_status}' is not one of completed, draft"
        rollout == 0 or (0 < rollout < 1), \
            "googleplay.Upload.rollout ${rollout} is not a user fraction above 0 and below 1 (0 is a full release)"
        rollout == 0 or release_status == "completed", \
            "googleplay.Upload.rollout needs release_status completed: Play stages a rollout of a release it publishes, never of a draft"
