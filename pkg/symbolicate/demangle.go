package symbolicate

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// XcrunSwiftDemangle is a Demangler running Xcode's swift-demangle
// (`swift-demangle` on PATH, else `xcrun swift-demangle`): the names Apple's
// own tools print, `Cart.checkout(discount:)`. It is an upload-time tool,
// run where the dSYMs are made; a machine without it uploads DWARF names.
func XcrunSwiftDemangle() Demangler {
	return func(mangled []string) (map[string]string, error) {
		var argv []string
		if p, err := exec.LookPath("swift-demangle"); err == nil {
			argv = []string{p}
		} else if p, err := exec.LookPath("xcrun"); err == nil {
			argv = []string{p, "swift-demangle"}
		} else {
			return nil, fmt.Errorf("no swift-demangle on PATH and no xcrun: install Xcode (or the Swift toolchain) where you upload dSYMs")
		}
		argv = append(argv, "--simplified", "--compact")
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin = strings.NewReader(strings.Join(mangled, "\n") + "\n")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%s: %v: %s", strings.Join(argv, " "), err, strings.TrimSpace(stderr.String()))
		}
		lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
		if len(lines) != len(mangled) {
			return nil, fmt.Errorf("swift-demangle returned %d names for %d", len(lines), len(mangled))
		}
		out := make(map[string]string, len(mangled))
		for i, m := range mangled {
			if d := strings.TrimSpace(lines[i]); d != "" && d != m {
				out[m] = d
			}
		}
		return out, nil
	}
}

// CxxFilt is a Demangler running a C++ demangler on PATH: llvm-cxxfilt (the
// NDK ships it), else c++filt (binutils, Xcode). It prints the names
// llvm-symbolizer and ndk-stack print, `shop::Cart::total(shop::Cart
// const*, int)`. Like XcrunSwiftDemangle it is an upload-time tool; a
// machine without one uploads DWARF names.
func CxxFilt() Demangler {
	return func(mangled []string) (map[string]string, error) {
		var prog string
		for _, name := range []string{"llvm-cxxfilt", "c++filt"} {
			if p, err := exec.LookPath(name); err == nil {
				prog = p
				break
			}
		}
		if prog == "" {
			return nil, fmt.Errorf("no llvm-cxxfilt or c++filt on PATH: add the NDK's toolchains/llvm/prebuilt/<host>/bin, or install binutils, where you upload libraries")
		}
		// -n: an ELF name has no extra leading underscore, which Xcode's
		// c++filt strips by default (Mach-O's convention).
		cmd := exec.Command(prog, "-n")
		cmd.Stdin = strings.NewReader(strings.Join(mangled, "\n") + "\n")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%s: %v: %s", prog, err, strings.TrimSpace(stderr.String()))
		}
		lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
		if len(lines) != len(mangled) {
			return nil, fmt.Errorf("%s returned %d names for %d", prog, len(lines), len(mangled))
		}
		out := make(map[string]string, len(mangled))
		for i, m := range mangled {
			if d := strings.TrimSpace(lines[i]); d != "" && d != m {
				out[m] = d
			}
		}
		return out, nil
	}
}
