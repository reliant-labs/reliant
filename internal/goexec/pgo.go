package goexec

// PGOOff is the go flag that ignores every committed default.pgo.
const PGOOff = "-pgo=off"

// WithPGOOff returns env with -pgo=off appended to its effective GOFLAGS (see
// WithTrimpath), unless that already sets -pgo: the user's own choice wins.
//
// Under Go's default, -pgo=auto, a main package with a default.pgo has its
// whole dependency graph compiled for its profile, apart from the plain build
// every other package shares. So one go command that covers such a main and
// other packages (`go test ./...`, a lint's load) compiles nearly every
// dependency twice. On control-plane, -pgo=off cut what a worktree writes to
// the build cache by 54% from empty and by 38 to 40% after an edit. A profile
// changes how code is optimized, never whether it compiles, passes or lints,
// so nothing that checks or iterates on code wants it. A release build does,
// for an env that opts in (kcl/schema.k PGO): forge passes that build's -pgo
// on its command line, which beats GOFLAGS.
func WithPGOOff(env []string) []string {
	return withPGOOff(env, goEnvFileFlags)
}

func withPGOOff(env []string, fileFlags func() string) []string {
	return withGoFlag(env, fileFlags, "pgo", PGOOff)
}

// PGOFlag is the -pgo value a go command started with env takes from GOFLAGS
// ("off", "auto" or a profile's path), and whether GOFLAGS sets one.
func PGOFlag(env []string) (value string, set bool) {
	return goFlagValue(effectiveGOFLAGS(env, goEnvFileFlags), "pgo")
}
