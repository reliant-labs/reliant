package storage

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const deadSocket = "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running"

// unreachableInspectText is what `docker buildx inspect` prints, exiting 0, for
// a builder whose daemon does not answer (buildx 0.31 and 0.39).
func unreachableInspectText(name string) string {
	return "Name:   " + name + "\nDriver: \nError:  " + deadSocket + "\n"
}

// desktopWithoutSocket is Docker Desktop without /var/run/docker.sock: the
// "default" builder is unreachable, the current context's is fine.
func desktopWithoutSocket(t *testing.T) *realBuildx {
	t.Helper()
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	fake := dockerDesktopBuildx()
	fake.builders["default"] = unreachableInspectText("default")
	return fake
}

func prunes(ran []string) []string {
	var out []string
	for _, c := range ran {
		if strings.Contains(c, "buildx prune ") {
			out = append(out, c)
		}
	}
	return out
}

// The built-in builder is in every policy nobody edited. Unreachable, it used
// to end the layer with "no Driver line" and the cache was never trimmed.
func TestGCTrimsTheActiveContextsBuilderWhenTheBuiltInIsUnreachable(t *testing.T) {
	fake := desktopWithoutSocket(t)
	var out strings.Builder
	r := Runner{Policy: DefaultPolicy(), Out: &out, Command: fake.command}
	if err := r.GC(context.Background(), true); err != nil {
		t.Fatalf("GC: %v", err)
	}
	got := prunes(fake.ran)
	if len(got) != 1 || !strings.HasPrefix(got[0], "[desktop-linux] buildx prune --builder desktop-linux ") {
		t.Fatalf("pruned %v, want the active context's builder only", got)
	}
	for _, want := range []string{deadSocket, "builder desktop-linux: the active Docker context's, maintained in its place"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output does not say %q:\n%s", want, out.String())
		}
	}

	fake.ran, out = nil, strings.Builder{}
	if err := r.Status(context.Background()); err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !strings.Contains(out.String(), "builder desktop-linux (budget") {
		t.Errorf("status does not report the stand-in:\n%s", out.String())
	}
}

func TestGCReportsAnUnreachableBuilderAndPrunesNoOtherInItsPlace(t *testing.T) {
	for _, tc := range []struct {
		name     string
		builders []string
		setup    func(*realBuildx)
		want     string
		wantRun  []string
	}{
		{
			name: "a builder someone named", builders: []string{"gone"},
			setup: func(f *realBuildx) { f.builders["gone"] = unreachableInspectText("gone") },
			want:  "builder gone: unreachable: " + deadSocket,
		},
		{
			// A docker-container builder fails inspect outright.
			name: "a builder buildx cannot inspect", builders: []string{"missing"},
			want: "builder missing: no builder",
		},
		{
			name: "the built-in beside a named one", builders: []string{"default", "relbuild"},
			want:    "builder default: unreachable: " + deadSocket,
			wantRun: []string{"[desktop-linux] buildx prune --builder relbuild"},
		},
		{
			name: "the active context's is unreachable too", builders: []string{"default"},
			setup: func(f *realBuildx) { f.builders["desktop-linux"] = unreachableInspectText("desktop-linux") },
			want:  "cannot stand in: builder desktop-linux: unreachable",
		},
		{
			name: "the active context has no docker-driver builder", builders: []string{"default"},
			setup: func(f *realBuildx) {
				f.builders["desktop-linux"] = buildxInspectText("desktop-linux", "docker-container", "desktop-linux")
			},
			want: "not Docker context desktop-linux's own docker-driver builder",
		},
		{
			name: "the default context is the active one", builders: []string{"default"},
			setup: func(f *realBuildx) { f.current = "default" },
			want:  "builder default: unreachable",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := desktopWithoutSocket(t)
			if tc.setup != nil {
				tc.setup(fake)
			}
			p := DefaultPolicy()
			p.Builders = tc.builders
			r := Runner{Policy: p, PolicyPath: "/etc/forge/storage.json", Command: fake.command}
			err := r.GC(context.Background(), true)
			if err == nil {
				t.Fatal("GC succeeded with an unreachable builder")
			}
			for _, want := range []string{tc.want, `the storage policy's "builders" list names it: change that list in /etc/forge/storage.json`} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error does not say %q: %v", want, err)
				}
			}
			got := prunes(fake.ran)
			if len(got) != len(tc.wantRun) || (len(got) == 1 && !strings.HasPrefix(got[0], tc.wantRun[0])) {
				t.Fatalf("pruned %v, want %v", got, tc.wantRun)
			}
		})
	}
}

// A context on another machine never stands in, whether the pass is refused at
// its front door or the builder is resolved on its own.
func TestUnreachableBuiltInNeverReachesAnotherMachine(t *testing.T) {
	fake := desktopWithoutSocket(t)
	fake.current = "prod"
	fake.builders["prod"] = buildxInspectText("prod", "docker", "prod")
	fake.drivers["prod"] = "docker"
	command := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.HasSuffix(strings.Join(args, " "), "context inspect") && fake.current == "prod" {
			return []byte(`[{"Endpoints":{"docker":{"Host":"ssh://prod"}}}]`), nil
		}
		return fake.command(ctx, name, args...)
	}
	r := Runner{Policy: DefaultPolicy(), Command: command}
	if err := r.GC(context.Background(), true); err == nil {
		t.Fatal("GC accepted a remote context")
	}
	err := r.builderGC(context.Background(), "default", true)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("refuses nonlocal Docker endpoint %q", "ssh://prod")) {
		t.Fatalf("builderGC = %v, want the remote endpoint refused", err)
	}
	if got := prunes(fake.ran); len(got) != 0 {
		t.Fatalf("pruned %v on another machine", got)
	}
}

// The policy's pinned context decides, not the shell's current one.
func TestUnreachableBuiltInFollowsThePoliciesContext(t *testing.T) {
	fake := desktopWithoutSocket(t)
	fake.current = "default"
	p := DefaultPolicy()
	p.DockerContext = "desktop-linux"
	command := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if joined := strings.Join(args, " "); joined == "--context desktop-linux context show" {
			return []byte("desktop-linux\n"), nil
		}
		return fake.command(ctx, name, args...)
	}
	if err := (Runner{Policy: p, Command: command}).builderGC(context.Background(), "default", true); err != nil {
		t.Fatal(err)
	}
	if got := prunes(fake.ran); len(got) != 1 || !strings.HasPrefix(got[0], "[desktop-linux] buildx prune --builder desktop-linux ") {
		t.Fatalf("pruned %v, want the policy context's builder", got)
	}
}
