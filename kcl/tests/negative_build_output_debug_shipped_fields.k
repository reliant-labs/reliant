# expect: is a dsym debug file, which a release files and does not ship: it takes no platform, uri_cmd or sbom_from
import forge

bad = forge.ShellBuild {
    cmd = "bundle exec fastlane build"
    outputs = [forge.BuildOutput {path = "build/Acme.xcarchive/dSYMs", kind = "dsym", client_app = "corewake-ios", uri_cmd = ["./url.sh"]}]
}
