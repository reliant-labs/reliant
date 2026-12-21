# expect: BuildOutput.version_cmd names no program
import forge

bad = forge.ShellBuild {
    cmd = "./scripts/package.sh"
    outputs = [forge.BuildOutput {path = "dist/app.tgz", version_cmd = [""]}]
}
