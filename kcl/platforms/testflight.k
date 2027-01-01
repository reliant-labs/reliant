"""
App Store Connect / TestFlight as a forge.OnExternal preset: forge records the
build in the release (a declared output with its build number) and uploads
exactly those bytes with `xcrun altool --upload-package`.

    import forge
    import forge.platforms.testflight

    ios = fw.Workload {
        name = "ios-app"
        kind = "tool"
        build = forge.ShellBuild {
            cwd = "ios"
            cmd = "bundle exec fastlane build"
            outputs = [forge.BuildOutput {
                path = "build/Acme.ipa"
                version_cmd = ["agvtool", "what-version", "-terse"]
            }]
        }
    }
    # deploy/kcl/prod/main.k
    wl.ios | {runtime = testflight.Upload {
        apple_id = "1234567890"
        bundle_id = "com.acme.app"
        short_version = "2.4.0"
        api_key = "ABC123DEFG"
        api_issuer = "69a6de7f-0000-47e3-e053-5b8c7c11a4d1"
    }}

The workload has no `image`, so the release identifies it by the build number
`version_cmd` printed, and the upload is handed it as FORGE_ARTIFACT_VERSION
(`--bundle-version`) with the release's own .ipa as FORGE_ARTIFACT_FILE. Run
the deploy on a macOS machine that built it (`forge env deploy` builds
first): a checkout whose .ipa is not the release's bytes is handed no file and
the upload fails, rather than shipping a different build. altool reads the API
key's AuthKey_<api_key>.p8 from a private_keys directory or
API_PRIVATE_KEYS_DIR (`xcrun altool --help`).

`testflight.Upload` IS a forge.OnExternal: add a `status` that prints the
latest processed build, {"version": "<build number>"}, for `forge env verify`
to compare with the release. Review, external testing and phased release stay
in App Store Connect.

App Store Connect keeps every build it accepts and refuses a build number it
has seen, so the build cannot be rolled back: `irreversible` says so, and
rolling the env back to an earlier release (`forge env deploy prod <older>`)
is refused for this workload before anything is written. Roll the rest of the
env back with `--target`, and ship a newer build of the app.
"""
import regex
import forge

schema Upload(forge.OnExternal):
    """Uploads the release's app build with `xcrun altool --upload-package`."""
    # The app's Apple ID: the number in App Store Connect > App Information.
    apple_id: str
    # The app's bundle identifier.
    bundle_id: str
    # CFBundleShortVersionString, the marketing version ("2.4.0").
    short_version: str
    # The App Store Connect API key ID, and its issuer ID.
    api_key: str
    api_issuer: str
    # The provider's public id (`--asc-public-id`), for an account in more
    # than one App Store Connect team; "" for one.
    asc_public_id: str = ""
    # The app's platform (`--type`): ios, macos or appletvos.
    app_type: str = "ios"

    irreversible = "App Store Connect keeps every build it accepts and refuses a build number it has seen, so an uploaded build cannot be rolled back"

    deploy = ["xcrun", "altool", "--upload-package", "$FORGE_ARTIFACT_FILE",
        "--type", app_type,
        "--apple-id", apple_id,
        "--bundle-id", bundle_id,
        "--bundle-version", "$FORGE_ARTIFACT_VERSION",
        "--bundle-short-version-string", short_version,
        "--apiKey", api_key,
        "--apiIssuer", api_issuer,
    ] + (["--asc-public-id", asc_public_id] if asc_public_id else [])

    check:
        regex.match(apple_id, r"^[0-9]+$"), "testflight.Upload.apple_id '${apple_id}' is not an Apple ID: the app's number in App Store Connect"
        regex.match(bundle_id, r"^[A-Za-z0-9.-]+$"), "testflight.Upload.bundle_id '${bundle_id}' is not a bundle identifier"
        short_version.strip() != "", "testflight.Upload.short_version is required: the CFBundleShortVersionString the build carries"
        api_key.strip() != "" and api_issuer.strip() != "", "testflight.Upload needs api_key and api_issuer: an App Store Connect API key"
        app_type in ["ios", "macos", "appletvos"], "testflight.Upload.app_type '${app_type}' is not one of ios, macos, appletvos"
