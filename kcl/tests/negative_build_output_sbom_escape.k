# expect: BuildOutput.sbom_from '../sbom.json' leaves the build's working directory
import forge

bad = forge.ShellBuild {
    cmd = "./scripts/package.sh"
    outputs = [forge.BuildOutput {path = "dist/app.tgz", sbom_from = "../sbom.json"}]
}
