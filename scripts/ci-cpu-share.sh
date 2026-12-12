#!/usr/bin/env bash
# The CPUs one gate (`task ci`, scripts/ci-premerge.sh) may use on a machine
# other heavy jobs share. Prints one line, "<cpus> <where that came from>";
# "0 ..." means export no share (FORGE_HEAVY_SHARE=off).
#
# Left alone, every go command, test binary and linter the gate starts sizes
# itself to the whole machine, and the gate starts a dozen at once: three
# gates on one 48-CPU host each ran 48 wide. So the gate takes the share
# pkg/hostslot gives a slot holder (DefaultShare), for the heavy-slot holders
# running now with this gate counted among them:
#
#   min(CPUs, max(2, min(3·CPUs / (2·busy), memory GiB / (2.5·busy))))
#
# A gate alone keeps the machine; one of four on 48 CPUs and 126 GiB gets 12.
# It is the same formula, in bash, because the gate runs before (and without)
# any forge built from this checkout, and the forge on PATH may predate it.
#
# In order:
#   FORGE_HEAVY_SHARE   a positive count, or off (hostslot.ShareEnv's knob)
#   GOMAXPROCS          a positive count already exported: a forge slot holder
#                       (`forge machine slot run`) or a harness's heavy-command
#                       wrapper already gave this gate its share
#   the formula         of the machine as the tightest cgroup cpu.max and
#                       memory.max on this process's path see it, never wider
#
# busy is read from `forge machine slot status --class heavy --json`; a gate
# inside a slot (FORGE_SLOT_HELD) is one of its holders, one outside it is
# counted on top. When it cannot be read (no forge with machine slots, no jq)
# the gate sees none of the others, and assumes 3: half the machine.
#
# CI_CPU_SHARE_CGROUP_ROOT and CI_CPU_SHARE_CGROUP point the cgroup reads at
# another tree (internal/ciguard's test); CI_CPU_SHARE_MEM_GIB fixes memory.
set -uo pipefail

case "${FORGE_HEAVY_SHARE:-}" in
  off | none) echo "0 FORGE_HEAVY_SHARE=${FORGE_HEAVY_SHARE}"; exit 0 ;;
  '' | auto | 0 | *[!0-9]*) ;;
  *) echo "${FORGE_HEAVY_SHARE} FORGE_HEAVY_SHARE"; exit 0 ;;
esac

# Every count falls back to a number when its source is unreadable or prints
# something else (no nproc, no /proc/meminfo, an empty slot status), so no
# arithmetic below sees an empty or non-numeric operand.
int_or() { [[ "$1" =~ ^[0-9]+$ ]] && echo "$1" || echo "$2"; }
cpus=$(int_or "$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null)" 4)
((cpus > 0)) || cpus=4
cpu_src=nproc
mem_kib=$(int_or "$(awk '/^MemTotal:/ { print $2 }' /proc/meminfo 2>/dev/null)" "")
[[ -n "$mem_kib" ]] || mem_kib=$(($(int_or "$(sysctl -n hw.memsize 2>/dev/null)" 0) / 1024))
root=${CI_CPU_SHARE_CGROUP_ROOT:-/sys/fs/cgroup}
cg=${CI_CPU_SHARE_CGROUP:-$(sed -n 's/^0:://p' /proc/self/cgroup 2>/dev/null)}
while [[ -n "$cg" ]]; do
  # cpu.max is "<quota> <period>", or "max <period>" for none.
  q="" p=""
  read -r q p 2>/dev/null <"$root$cg/cpu.max" || q=max
  p=$(int_or "$p" 0)
  case "$q" in
    '' | max | *[!0-9]*) ;;
    *) if ((${p:-0} > 0 && q / p < cpus)); then cpus=$((q / p > 0 ? q / p : 1)) cpu_src="cgroup cpu.max"; fi ;;
  esac
  m=$(cat "$root$cg/memory.max" 2>/dev/null || echo max)
  case "$m" in '' | max | *[!0-9]*) ;; *) if ((m / 1024 < mem_kib)); then mem_kib=$((m / 1024)); fi ;; esac
  [[ "$cg" == / ]] && break
  cg=$(dirname "$cg")
done

case "${GOMAXPROCS:-}" in
  '' | 0 | *[!0-9]*) ;;
  *) echo "$((GOMAXPROCS < cpus ? GOMAXPROCS : cpus)) GOMAXPROCS from the environment"; exit 0 ;;
esac

mem_gib=$(int_or "${CI_CPU_SHARE_MEM_GIB:-$((mem_kib / 1048576))}" 0)
slotforge=()
if command -v forge >/dev/null 2>&1; then
  slotforge=(forge)
elif command -v reliant >/dev/null 2>&1; then
  slotforge=(reliant forge)
fi
holders=
if ((${#slotforge[@]})); then
  holders=$({ "${slotforge[@]}" machine slot status --class heavy --json | jq -e '.holders | arrays | length'; } 2>/dev/null) || holders=
fi
case "$holders" in
  '' | *[!0-9]*) busy=3 busy_src="heavy-slot holders unreadable, assumed 3" ;;
  *)
    busy=$holders
    [[ -n "${FORGE_SLOT_HELD:-}" ]] || busy=$((busy + 1))
    ((busy > 0)) || busy=1
    busy_src="$busy busy"
    ;;
esac
share=$((3 * cpus / (2 * busy)))
if ((mem_gib > 0 && mem_gib * 2 / (5 * busy) < share)); then share=$((mem_gib * 2 / (5 * busy))); fi
((share >= 2)) || share=2
((share <= cpus)) || share=$cpus
echo "$share share of $cpus CPUs ($cpu_src), $mem_gib GiB, $busy_src"
