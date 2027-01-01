#!/usr/bin/env bash
# Builds testdata/ndk from shop.cpp with an Android NDK (r27c:
# https://dl.google.com/android/repository/android-ndk-r27c-darwin.zip) and
# writes what ndk-stack makes of the backtraces. Usage:
#   NDK=/path/to/android-ndk-r27c ./build.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=$here/../../ndk
bin=$(echo "$NDK"/toolchains/llvm/prebuilt/*/bin)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$here/shop.cpp" "$work/"
cd "$work"

# The prefix maps keep the build machine's paths out of the DWARF: the
# source reads /src/shop.cpp, the NDK's headers /ndk/....
cxx() {
  "$bin/clang++" --target=aarch64-linux-android24 -O2 -fPIC -shared -fvisibility=hidden -nostdlib++ \
    -ffile-prefix-map="$work"=/src -ffile-prefix-map="$NDK"=/ndk -Wl,--build-id=sha1 "$@" shop.cpp
}
mkdir -p "$out/dwarf5" "$out/stripped"
cxx -g -o "$out/libshop.so"
cxx -gdwarf-5 -o "$out/dwarf5/libshop.so"
# What Gradle packages into the APK.
"$bin/llvm-strip" --strip-unneeded -o "$out/stripped/libshop.so" "$out/libshop.so"
chmod -x "$out/libshop.so" "$out/dwarf5/libshop.so" "$out/stripped/libshop.so"

id=$("$bin/llvm-readelf" -n "$out/libshop.so" | awk '/Build ID/ {print $3}')
lib='/data/app/~~4kq9VfJtS1aTzXh0bdg6Bw==/com.example.shop-Q2k5uA8w1Gq0Yd7yWfZx3g==/lib/arm64/libshop.so'
# The pcs are libshop.so's own: the `bl abort` in checkout (Cart::total
# inlined), the `bl` calls in Store::buy and the JNI function, and the `brk`
# Ledger::post (inlined) traps on. A caller's pc is its call instruction, as
# debuggerd prints it (libunwindstack moves a return address back by 4 on
# arm64). Check them against `llvm-objdump -d -C libshop.so` after a
# toolchain change. The libc and libart frames are a device's.
cat > "$out/abort.txt" <<EOF
*** *** *** *** *** *** *** *** *** *** *** *** *** *** *** ***
Build fingerprint: 'google/oriole/oriole:14/AP2A.240805.005/12025142:user/release-keys'
ABI: 'arm64'
pid: 8123, tid: 8123, name: com.example.shop  >>> com.example.shop <<<
signal 6 (SIGABRT), code -1 (SI_QUEUE), fault addr --------
backtrace:
      #00 pc 000000000005e1e4  /apex/com.android.runtime/lib64/bionic/libc.so (abort+164) (BuildId: 5bd4b2a0f3a7c1e9d1e3b0a56b3f8c2e)
      #01 pc 00000000000017d0  $lib (BuildId: $id)
      #02 pc 0000000000001818  $lib (BuildId: $id)
      #03 pc 00000000000017e0  $lib (Java_com_example_shop_Cart_checkout+12) (BuildId: $id)
      #04 pc 0000000000355830  /apex/com.android.art/lib64/libart.so (art_quick_generic_jni_trampoline+144) (BuildId: 2b5f5c2d7c9e1a3b4c5d6e7f8091a2b3)
EOF
cat > "$out/trap.txt" <<EOF
*** *** *** *** *** *** *** *** *** *** *** *** *** *** *** ***
ABI: 'arm64'
signal 5 (SIGTRAP), code 1 (TRAP_BRKPT), fault addr 0x00000072f5a1c800
backtrace:
      #00 pc 0000000000001800  $lib (Java_com_example_shop_Ledger_post+16) (BuildId: $id)
      #01 pc 0000000000355830  /apex/com.android.art/lib64/libart.so (art_quick_generic_jni_trampoline+144) (BuildId: 2b5f5c2d7c9e1a3b4c5d6e7f8091a2b3)
EOF
mkdir sym && cp "$out/libshop.so" sym/
"$NDK/ndk-stack" -sym sym -i "$out/abort.txt" > "$out/abort_ndk_stack.txt"
"$NDK/ndk-stack" -sym sym -i "$out/trap.txt" > "$out/trap_ndk_stack.txt"
# The DWARF 5 build resolves to the same frames (the tests hold both to
# abort_ndk_stack.txt).
id5=$("$bin/llvm-readelf" -n "$out/dwarf5/libshop.so" | awk '/Build ID/ {print $3}')
mkdir sym5 && cp "$out/dwarf5/libshop.so" sym5/
sed "s/$id/$id5/g" "$out/abort.txt" > abort5.txt
"$NDK/ndk-stack" -sym sym5 -i abort5.txt | sed "s/$id5/$id/g" | diff - "$out/abort_ndk_stack.txt"
echo "libshop.so BuildId $id; dwarf5/libshop.so BuildId $id5"
