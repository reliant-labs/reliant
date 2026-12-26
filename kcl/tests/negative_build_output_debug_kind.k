# expect: BuildOutput.kind 'pdb' is not a debug file kind
import forge

bad = forge.ShellBuild {
    cmd = "./gradlew :app:bundleRelease"
    outputs = [forge.BuildOutput {path = "app/build/app.pdb", kind = "pdb", client_app = "corewake-android"}]
}
