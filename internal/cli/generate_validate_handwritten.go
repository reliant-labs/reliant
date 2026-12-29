package cli

// generate_validate_handwritten.go — a compile failure that is entirely in
// hand-written code keeps the run's output instead of rolling it back.
//
// The case that asked: a developer adds an rpc to a proto and, in the same
// change, writes its handler against the request and response types
// `forge generate` is about to emit. The first generate emits them, and the
// compile check then fails on a slip in the handler (a misspelled getter, a
// field the message does not have). The rollback undid EVERY file the run
// wrote, the new types included, so the tree went back to a handler naming
// types that do not exist. Every fix had to be made blind, every retry
// rolled back again on the next slip, and the only way out was
// --keep-on-build-failure (control-plane#5632).
//
// Rolling back is right when forge's own output is what does not compile:
// the generated code is suspect, and the pre-run tree is the safer one to
// leave. It protects nothing when every error is in a file the developer
// owns. The generated output is a function of the inputs the developer
// changed, the pre-run tree is no closer to compiling (it is missing what
// the hand-written code was written against), and the errors are theirs to
// fix in place either way. So, after attribution (generate_validate_scope.go)
// finds the failure is not pre-existing, the compile check asks one more
// question: does every error cite a hand-written Go file of its own package?
//
//   - Yes: the run KEEPS its files, as --keep-on-build-failure would. It
//     still fails: the errors are printed, the run exits non-zero, and it is
//     never memoized or recorded as a verified fixed point, so the next
//     plain `forge generate` checks the tree again.
//   - No: an error in a generated file (`Code generated … DO NOT EDIT`, a
//     forge:hash stamp) or a reconciled one (compose.go), an error with no
//     file, or a truncated error list ("too many errors" may hide one in a
//     generated file) rolls back exactly as before.
//
// Packages cmd/go did not compile because a failing package sits under them
// are type-checked from source (blockedBuildDiagnostics); an error found
// there must cite a hand-written file too, or the run rolls back.
//
// --strict never keeps: a run under it rolls back on any compile error.

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// handWrittenCompile is a compile failure the run keeps its output past:
// every error cites a hand-written file.
type handWrittenCompile struct {
	// files are the project-relative files the errors cite.
	files []string
}

// keepsOutput decides whether the compile failure in pkgs, with extra the
// diagnostics of the packages it kept from compiling
// (blockedBuildDiagnostics), is entirely in hand-written code. ok=false
// when any of it is, or may be, in code forge generates, including when the
// supplemental source check was incomplete.
func (s *generateWriteScope) keepsOutput(projectDir string, pkgs []*listedPackage, extra string, complete bool) (_ *handWrittenCompile, ok bool) {
	if s == nil || !complete {
		return nil, false
	}
	root, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, false
	}
	hw, ok := handWrittenErrors(projectDir, root, pkgs)
	if !ok {
		return nil, false
	}
	for _, text := range hw.own {
		// The compiler stops after ten errors: the ones it did not print
		// may be in a generated file.
		if strings.Contains(text, ": too many errors") {
			return nil, false
		}
	}
	files := append([]string(nil), hw.files...)
	for _, line := range strings.Split(extra, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "# ") {
			continue
		}
		rel := errorLineFile(line)
		if rel == "" || filepath.IsAbs(rel) || !isHandWrittenSource(filepath.Join(root, filepath.FromSlash(rel))) {
			return nil, false
		}
		if !slices.Contains(files, rel) {
			files = append(files, rel)
		}
	}
	return &handWrittenCompile{files: files}, true
}

// keptHandWrittenFailure reports whether err is a compile failure the
// validate step keeps the run's output past (keepsOutput).
func keptHandWrittenFailure(err error) bool {
	var ve *validateBuildError
	return errors.As(err, &ve) && ve.handWritten != nil
}

// reportKeptHandWrittenFailure ends a run whose compile check failed only in
// hand-written code: it says the files were kept and why, what to do next,
// and repeats the compiler's errors so they are the last thing on screen.
func reportKeptHandWrittenFailure(w io.Writer, err error) {
	var ve *validateBuildError
	if !errors.As(err, &ve) || ve.handWritten == nil {
		return
	}
	fmt.Fprintf(w, "\n📝 The project does not compile, and every error is in hand-written code (%s). This run's generated "+
		"files were KEPT, not rolled back: that code is written against what this run generates (a new rpc's request "+
		"and response types, a regenerated interface), and a rollback would remove it again. Fix the errors below, "+
		"then run `%s generate` again: it checks the tree again, and only a run that passes is recorded as verified. "+
		"If an error is there because the generated code is wrong rather than the hand-written code, that is a forge "+
		"bug worth reporting.\n", listSome(ve.handWritten.files), Name())
	reprintCompilerOutput(err, "")
}
