// Copyright (c) 2025 Reliant Labs

package machinefingerprint

import (
	"regexp"
	"strings"
	"testing"
)

var fingerprintShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestDeriveIsStableAndHidesTheRawID(t *testing.T) {
	raw := "564D1E9B-7C52-5D8B-9F1E-0A2B3C4D5E6F"
	a := derive(raw, "501")
	if !fingerprintShape.MatchString(a) {
		t.Fatalf("derive = %q; want 64 lowercase hex digits", a)
	}
	if b := derive(raw, "501"); b != a {
		t.Fatalf("derive is not stable: %q then %q", a, b)
	}
	// The case and padding of the OS's answer must not split one machine.
	if b := derive("  "+strings.ToLower(raw)+"\n", " 501 "); b != a {
		t.Fatalf("derive depends on case or whitespace: %q vs %q", a, b)
	}
	if strings.Contains(a, strings.ToLower(strings.ReplaceAll(raw, "-", ""))) {
		t.Fatalf("derive leaks the raw machine id: %q", a)
	}
}

func TestDeriveSeparatesOSUsersAndMachines(t *testing.T) {
	base := derive("machine-a", "501")
	if other := derive("machine-a", "502"); other == base {
		t.Fatal("two OS users on one machine must have two fingerprints")
	}
	if other := derive("machine-b", "501"); other == base {
		t.Fatal("two machines must have two fingerprints")
	}
	// The separator: ("ab","c") is not ("a","bc").
	if derive("ab", "c") == derive("a", "bc") {
		t.Fatal("the inputs run together")
	}
}

func TestDeriveIsEmptyWithoutBothInputs(t *testing.T) {
	if got := derive("", "501"); got != "" {
		t.Fatalf("derive without a machine id = %q; want empty", got)
	}
	if got := derive("machine-a", "  "); got != "" {
		t.Fatalf("derive without a user = %q; want empty", got)
	}
}

func TestParseIOPlatformUUID(t *testing.T) {
	out := `+-o J316sAP  <class IOPlatformExpertDevice, id 0x100000202, registered, matched, active, busy 0 (2 ms), retain 39>
    {
      "IOPlatformSerialNumber" = "C02XXXXXXX"
      "IOPlatformUUID" = "564D1E9B-7C52-5D8B-9F1E-0A2B3C4D5E6F"
      "IOPolledInterface" = "AppleARMWatchdogTimerHibernateHandler is not serializable"
    }
`
	if got := parseIOPlatformUUID(out); got != "564D1E9B-7C52-5D8B-9F1E-0A2B3C4D5E6F" {
		t.Fatalf("parseIOPlatformUUID = %q", got)
	}
	if got := parseIOPlatformUUID("no such line"); got != "" {
		t.Fatalf("parseIOPlatformUUID without the key = %q; want empty", got)
	}
}

func TestInContainer(t *testing.T) {
	if inContainer(func(string) bool { return false }) {
		t.Fatal("no marker present must not read as a container")
	}
	if !inContainer(func(p string) bool { return p == "/run/.containerenv" }) {
		t.Fatal("a Podman marker must read as a container")
	}
}
