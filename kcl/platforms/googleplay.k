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
checkout's fastlane/metadata. The default track is `internal`; promotion to
production, review and staged rollouts stay in Play Console (or a replaced
`deploy`). A new app that has never been published only takes
`release_status = "draft"`.

`googleplay.Upload` IS a forge.OnExternal: add a `status` that prints the
track's latest versionCode, {"version": "<versionCode>"}, for
`forge env verify` to compare with the release. Play refuses a versionCode
it has seen, so a build cannot be re-uploaded or un-shipped: recovery is
shipping a new one.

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

    deploy = ["fastlane", "supply",
        "--aab=$FORGE_ARTIFACT_FILE",
        "--package_name=" + package_name,
        "--track=" + track,
        "--release_status=" + release_status,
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
