# How the fixtures were made

Real build outputs, so the tests check this package against the platforms' own
tools rather than against what we think the formats say.

## apple/

Xcode 15.4, on an arm64 Mac, in /tmp/shopfx (the prefix maps keep the build
machine's paths out of the DWARF; the files read `/src/main.swift`):

```bash
F="-g -O -module-name Shop -module-cache-path /tmp/shopfx/mc -debug-prefix-map /tmp/shopfx=/src -debug-prefix-map /private/tmp/shopfx=/src"
xcrun swiftc $F -target arm64-apple-macos13  -c main.swift -o main.o
xcrun swiftc $F -target x86_64-apple-macos13 -c main.swift -o main_x86.o
xcrun swiftc -target arm64-apple-macos13 main.o -o Shop
xcrun swiftc -target x86_64-apple-macos13 main_x86.o -o Shop_x86
lipo -create Shop Shop_x86 -output ShopFat && xcrun dsymutil ShopFat -o ShopFat.dSYM
cp ShopFat.dSYM/Contents/Resources/DWARF/ShopFat ../apple/Shop

xcrun clang -gdwarf-4 -O2 -fdebug-prefix-map=/tmp/shopfx=/src -fdebug-prefix-map=/private/tmp/shopfx=/src \
  -target arm64-apple-macos13 -c util.c -o util.o
xcrun clang -target arm64-apple-macos13 util.o -o Avg && xcrun dsymutil Avg -o Avg.dSYM
cp Avg.dSYM/Contents/Resources/DWARF/Avg ../apple/Avg
```

Running `./Shop` and `./Avg` traps; the offsets in the tests are the frames of
the crash reports macOS wrote (`~/Library/Logs/DiagnosticReports/*.ips`), and
the expected frames are `atos -o <DWARF file> -arch arm64 -l 0x100000000 -i
<address - 1>` for each.

## android/

R8 8.5.35 (`com.android.tools:r8` from maven.google.com) in
`maven:3.9-eclipse-temurin-21`, with `android/run.sh` and `android/rules.pro`:
`inline/` is R8 inlining everything into `Store.main` (rules keep only
`Store.main`); `obfuscated/` keeps the classes with `allowobfuscation` and calls
them from a kept `Main`. `stack.txt` is the R8 output's own crash, and
`retraced.txt` is `com.android.tools.r8.retrace.Retrace mapping.txt stack.txt`.

## ndk/

Android NDK r27c (27.2.12479018, the darwin zip from
`https://dl.google.com/android/repository/android-ndk-r27c-darwin.zip`):

```bash
NDK=/path/to/android-ndk-r27c ./ndk/build.sh
```

builds `ndk/shop.cpp` with the NDK's clang for arm64-v8a
(`--target=aarch64-linux-android24 -O2 -fvisibility=hidden`, prefix maps to
`/src` and `/ndk`) into `../ndk/libshop.so` (`-g`: DWARF 4, the NDK's
default), `../ndk/dwarf5/libshop.so` (`-gdwarf-5`) and
`../ndk/stripped/libshop.so` (the first through `llvm-strip
--strip-unneeded`, what Gradle packages). The build is deterministic: the same
NDK writes the same build-ids.

`abort.txt` and `trap.txt` are backtraces in debuggerd's tombstone format
(`tombstone_proto_to_text.cpp`) written by `build.sh` over libshop.so's own
addresses, not captured from a device: the pcs are the `bl abort` in
`checkout` (with `Cart::total` inlined into it), the `bl` calls in
`Store::buy` and `Java_com_example_shop_Cart_checkout`, and the `brk` that
`Ledger::post` (inlined into `Java_com_example_shop_Ledger_post`) traps on. A
caller's pc is its call instruction, which is what debuggerd prints:
libunwindstack's `Unwinder` subtracts the pc adjustment (4 on arm64) from
every frame after the first (`frame->rel_pc = rel_pc - pc_adjustment`). The
libc and libart frames are a device's, illustrative. `*_ndk_stack.txt` is
`ndk-stack -sym <dir with libshop.so> -i <backtrace>` (llvm-symbolizer
underneath), the frames the tests expect; `build.sh` also checks that the
DWARF 5 build resolves to the same ones.

## js/

```bash
npx esbuild@0.24.0 js/src/main.ts --bundle --minify --sourcemap --outfile=index.android.bundle --platform=node
node index.android.bundle                       # stack_v8.txt
node --enable-source-maps index.android.bundle  # stack_node_symbolicated.txt
```
