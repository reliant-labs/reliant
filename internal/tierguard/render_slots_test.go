package tierguard

import (
	"fmt"
	"os"
	"testing"
)

func TestRenderSlotsEffectiveMemory(t *testing.T) {
	const gib = uint64(1 << 30)
	for _, tt := range []struct {
		name      string
		overrides map[string]string
		missing   string
		n, want   int
	}{
		{name: "large budget", n: 4, want: 4},
		{name: "fixture cap", n: 1, want: 1},
		{name: "host below cgroup", overrides: map[string]string{
			"/proc/meminfo": "MemAvailable: 12582912 kB\n",
		}, n: 4, want: 2},
		{name: "host exceeds cgroup limit", overrides: map[string]string{
			"/sys/fs/cgroup/job/memory.max": fmt.Sprint(16 * gib),
		}, n: 4, want: 2},
		{name: "current usage reduces budget", overrides: map[string]string{
			"/sys/fs/cgroup/job/memory.current": fmt.Sprint(46 * gib),
		}, n: 4, want: 3},
		{name: "ancestor budget", overrides: map[string]string{
			"/sys/fs/cgroup/memory.max":     fmt.Sprint(20 * gib),
			"/sys/fs/cgroup/memory.current": fmt.Sprint(4 * gib),
		}, n: 4, want: 2},
		{name: "over limit does not underflow", overrides: map[string]string{
			"/sys/fs/cgroup/job/memory.current": fmt.Sprint(65 * gib),
		}, n: 4, want: 2},
		{name: "unlimited leaf still checks ancestor", overrides: map[string]string{
			"/sys/fs/cgroup/job/memory.max": "max",
			"/sys/fs/cgroup/memory.max":     fmt.Sprint(12 * gib),
			"/sys/fs/cgroup/memory.current": "0",
		}, n: 4, want: 2},
		{name: "v1 retains cap", overrides: map[string]string{
			"/proc/self/cgroup": "5:memory:/job\n",
		}, n: 4, want: 2},
		{name: "hybrid retains cap", overrides: map[string]string{
			"/proc/self/cgroup": "0::/job\n5:memory:/job\n",
		}, n: 4, want: 2},
		{name: "namespaced mount retains cap", overrides: map[string]string{
			"/proc/self/mountinfo": "1 2 0:1 /hidden /sys/fs/cgroup rw - cgroup2 cgroup rw\n",
		}, n: 4, want: 2},
		{name: "missing usage retains cap", missing: "/sys/fs/cgroup/job/memory.current", n: 4, want: 2},
		{name: "missing ancestor retains cap", missing: "/sys/fs/cgroup/memory.max", n: 4, want: 2},
		{name: "missing proc retains cap", missing: "/proc/meminfo", n: 4, want: 2},
		{name: "malformed usage retains cap", overrides: map[string]string{
			"/sys/fs/cgroup/job/memory.current": "unknown",
		}, n: 4, want: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				"/proc/meminfo":                     "MemAvailable: 134217728 kB\n",
				"/proc/self/cgroup":                 "0::/job\n",
				"/proc/self/mountinfo":              "1 2 0:1 / /sys/fs/cgroup rw - cgroup2 cgroup rw\n",
				"/sys/fs/cgroup/memory.max":         "max\n",
				"/sys/fs/cgroup/job/memory.max":     fmt.Sprint(64 * gib),
				"/sys/fs/cgroup/job/memory.current": "0\n",
			}
			for path, value := range tt.overrides {
				files[path] = value
			}
			delete(files, tt.missing)
			readFile := func(path string) ([]byte, error) {
				value, ok := files[path]
				if !ok {
					return nil, os.ErrNotExist
				}
				return []byte(value), nil
			}
			if got := renderSlotsWithMemory(tt.n, readFile); got != tt.want {
				t.Fatalf("render slots = %d, want %d", got, tt.want)
			}
		})
	}
}
