// Package symbolicate turns a mobile app's crash and error stacks into
// source frames, and fingerprints them so the issues of a forge.ClientApp
// group on what crashed instead of on how the crash was reported.
//
// A release build of an app reports stacks nobody can read: an iOS crash is a
// list of (binary UUID, offset) pairs, an Android crash names classes R8
// renamed to `a.b.c` (a native one, pcs in stripped libraries), a React
// Native error names positions in a minified (or Hermes bytecode) bundle. The build's debug files say what those were:
//
//	platform       debug file                          frames it resolves
//	ios            the dSYM of each binary (per UUID)   MetricKit call stack trees, crash
//	                                                    report and callStackSymbols lines
//	android        R8/ProGuard mapping.txt              Java/Kotlin stack traces
//	android (NDK)  each unstripped .so (per build-id)   native backtraces as debuggerd
//	                                                    prints them (tombstones, logcat)
//	react-native   the bundle's source map              Hermes, JSC and V8 stack lines
//
// One build's debug files are a [Build], read from an fs.FS holding a
// [Manifest] (manifest.json) and the files it lists: the same layout on disk
// (`.forge/client-symbols/<env>/<app>/<build>/`, a self-hosted env) and in
// the OCI artifact the control plane stores for a hosted one. [Build.Symbolicate]
// resolves a parsed [Stack] through it.
//
// # Fingerprint csfp1
//
// A symbolicated stack is grouped by [Fingerprint]:
//
//	csfp1 = lowercase hex of the first 8 bytes of
//	        SHA-256("csfp1" US service US type US key(frame 1) US … US key(frame n))
//
// over the first five in-app frames that resolved (no in-app frame: the first
// three that resolved). A frame's key is its source file's base name and its
// function, never a line: lines move between builds and would split the issue
// of one crash into one issue per build. The message is not part of it: a
// crash's message is either constant (MetricKit's "Trace, breakpoint, etc."
// for every Swift trap) or carries values, and the frames are what tell two
// crashes apart. A stack with no resolved frame has no csfp1: it keeps the
// server fingerprint (pkg/obsquery's sfp) it was grouped by before its
// symbols were uploaded, so uploading symbols only ever SPLITS what the
// unsymbolicated grouping lumped (every EXC_BREAKPOINT of an app in one
// issue), never re-keys a stack it cannot read.
//
// # What is an error
//
// Nothing in a stack is an error: a frame of a binary with no uploaded dSYM
// (or a library with no uploaded unstripped .so), a class the mapping does
// not name or a position no source map covers is returned as reported, with
// Symbolicated false. The functions that read
// debug files return an error for a file that is not one ([ErrNotDebugFile]
// wraps it), which is what an upload refuses.
package symbolicate
