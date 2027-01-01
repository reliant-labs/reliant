# expect: BuildOutput 'app/build/outputs/mapping/release/mapping.txt' is a mapping debug file of no app
import forge

bad = forge.ShellBuild {
    cmd = "./gradlew :app:bundleRelease"
    outputs = [forge.BuildOutput {path = "app/build/outputs/mapping/release/mapping.txt", kind = "mapping"}]
}
