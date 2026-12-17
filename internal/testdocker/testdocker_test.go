// Copyright (c) 2025 Reliant Labs
package testdocker

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestParseStatStart(t *testing.T) {
	// Fields 3..21 then starttime (22) = 987654, then the rest.
	tail := " S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 987654 19 20\n"
	for _, tc := range []struct{ name, stat, want string }{
		{"plain", "4242 (go)" + tail, "987654"},
		{"comm with spaces", "4242 (my test bin)" + tail, "987654"},
		{"comm with a paren", "4242 (a) b (c))" + tail, "987654"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseStatStart(tc.stat)
			if err != nil || got != tc.want {
				t.Fatalf("parseStatStart(%q) = %q, %v; want %q", tc.stat, got, err, tc.want)
			}
		})
	}
	for _, bad := range []string{"", "4242 no paren S 1 2", "4242 (go) S 1 2 3"} {
		if got, err := parseStatStart(bad); err == nil {
			t.Errorf("parseStatStart(%q) = %q, want an error", bad, got)
		}
	}
}

// TestLabelsNameThisProcess: on Linux the flags carry the three owner labels
// in the shared contract's formats; elsewhere only the suite label.
func TestLabelsNameThisProcess(t *testing.T) {
	got := map[string]string{}
	f := Labels("dashsql")
	for i := 0; i < len(f); i += 2 {
		if f[i] != "--label" {
			t.Fatalf("flag %d = %q, want --label: %q", i, f[i], f)
		}
		k, v, _ := strings.Cut(f[i+1], "=")
		got[k] = v
	}
	if got[LabelTest] != "dashsql" {
		t.Fatalf("%s = %q, want dashsql", LabelTest, got[LabelTest])
	}
	if runtime.GOOS != "linux" {
		if len(got) != 1 {
			t.Fatalf("off Linux the owner labels are omitted, got %v", got)
		}
		return
	}
	if got[LabelOwnerPID] != strconv.Itoa(os.Getpid()) {
		t.Errorf("%s = %q, want %d", LabelOwnerPID, got[LabelOwnerPID], os.Getpid())
	}
	boot, ns, ok := strings.Cut(got[LabelOwnerHost], "/")
	if !ok || len(boot) != 36 || !strings.HasPrefix(ns, "pid:[") {
		t.Errorf("%s = %q, want <boot_id>/pid:[<inode>]", LabelOwnerHost, got[LabelOwnerHost])
	}
	if n, err := strconv.ParseUint(got[LabelOwnerStart], 10, 64); err != nil || n == 0 {
		t.Errorf("%s = %q, want a start time in clock ticks", LabelOwnerStart, got[LabelOwnerStart])
	}
}
