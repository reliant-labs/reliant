// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemoninstance"
	"github.com/reliant-labs/reliant/internal/toolexec/bootstrap"
)

// A project can lie in a different folder on each machine, so which project a
// folder is comes from the checkouts (ListProjectDaemons) as well as from the
// project's own path, the folder of the machine that created it.

// projectFolderLister is what finding the project of a folder needs.
type projectFolderLister interface {
	projectLister
	projectDaemonLister
}

// matchProjectFolderRef is matchProjectRef for a ref that may also be the
// folder of a checkout: an id or a name first, else the project that folder is
// (projectOfFolder). hereOnly, for a command that deletes, takes a checkout's
// word only when it is on this computer: the same path on another machine can
// hold something else.
func matchProjectFolderRef(ctx context.Context, client projectFolderLister, projects []*reliantv1.Project, ref, notFound string, hereOnly bool) (*reliantv1.Project, error) {
	abs, err := filepath.Abs(ref)
	if err != nil || slices.ContainsFunc(projects, func(p *reliantv1.Project) bool { return p.GetId() == ref || p.GetName() == ref }) {
		return matchProjectRef(projects, ref, notFound)
	}
	machines := localMachines()
	var checkouts projectDaemonLister = client
	if hereOnly {
		checkouts = checkoutsOn{client, machines}
	}
	p, err := projectOfFolder(ctx, checkouts, projects, abs, machines, func(dir string) int {
		if dir != ref && filepath.Clean(dir) != abs {
			return -1
		}
		return 0
	})
	if err == nil && p == nil {
		err = fmt.Errorf(notFound, ref)
	}
	return p, err
}

// checkoutsOn lists only the checkouts on machines.
type checkoutsOn struct {
	client   projectDaemonLister
	machines map[string]bool
}

func (c checkoutsOn) ListProjectDaemons(ctx context.Context, req *connect.Request[reliantv1.ListProjectDaemonsRequest]) (*connect.Response[reliantv1.ListProjectDaemonsResponse], error) {
	resp, err := c.client.ListProjectDaemons(ctx, req)
	if err != nil {
		return nil, err
	}
	rows := slices.DeleteFunc(slices.Clone(resp.Msg.GetProjectDaemons()), func(pd *reliantv1.ProjectDaemon) bool {
		return !c.machines[pd.GetDaemonId()]
	})
	return connect.NewResponse(&reliantv1.ListProjectDaemonsResponse{ProjectDaemons: rows}), nil
}

// listAllProjects reads every page of the caller's projects: the server
// answers 100 at most per call.
func listAllProjects(ctx context.Context, client projectLister) ([]*reliantv1.Project, error) {
	const page = 100
	var all []*reliantv1.Project
	for offset := int32(0); ; offset += page {
		resp, err := client.ListProjects(ctx, connect.NewRequest(&reliantv1.ListProjectsRequest{Limit: page, Offset: offset}))
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Msg.GetProjects()...)
		if len(resp.Msg.GetProjects()) < page {
			return all, nil
		}
	}
}

// How strongly a folder says which project it is.
const (
	byProjectPath  = iota // the folder of the machine that created the project
	byCheckout            // a checkout on some machine
	byCheckoutHere        // a checkout on the machine asked about
)

// projectOfFolder is the project among projects that a folder belongs to, nil
// when none. depth is how specifically one of a project's folders holds the
// folder asked about, negative when it does not; the deepest wins. At one depth
// a checkout on one of machines beats another machine's, which beats a
// project's own path. Several projects that fit equally are refused.
func projectOfFolder(ctx context.Context, client projectDaemonLister, projects []*reliantv1.Project,
	folder string, machines map[string]bool, depth func(dir string) int) (*reliantv1.Project, error) {
	resp, err := client.ListProjectDaemons(ctx, connect.NewRequest(&reliantv1.ListProjectDaemonsRequest{}))
	// A server without the rpc leaves the projects' own paths.
	if err != nil && connect.CodeOf(err) != connect.CodeUnimplemented {
		return nil, fmt.Errorf("listing where the projects are checked out: %w", err)
	}
	var checkouts []*reliantv1.ProjectDaemon
	if err == nil {
		checkouts = resp.Msg.GetProjectDaemons()
	}

	byID := make(map[string]*reliantv1.Project, len(projects))
	for _, p := range projects {
		byID[p.GetId()] = p
	}
	var best []*reliantv1.Project
	bestDepth, bestKind := -1, -1
	consider := func(p *reliantv1.Project, dir string, kind int) {
		if p == nil || dir == "" {
			return
		}
		d := depth(dir)
		switch {
		case d < 0 || d < bestDepth || (d == bestDepth && kind < bestKind):
			return
		case d > bestDepth || kind > bestKind:
			best, bestDepth, bestKind = nil, d, kind
		}
		if !slices.Contains(best, p) {
			best = append(best, p)
		}
	}
	for _, pd := range checkouts {
		// A clone still landing, or failed, has no folder yet. Rows from
		// before install_state read as installed.
		switch pd.GetInstallState() {
		case reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED,
			reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_UNSPECIFIED:
		default:
			continue
		}
		kind := byCheckout
		if machines[pd.GetDaemonId()] {
			kind = byCheckoutHere
		}
		consider(byID[pd.GetProjectId()], pd.GetPath(), kind)
	}
	for _, p := range projects {
		consider(p, p.GetPath(), byProjectPath)
	}

	switch len(best) {
	case 0:
		return nil, nil
	case 1:
		return best[0], nil
	}
	return nil, &sharedFolderError{folder: folder, projects: best}
}

// sharedFolderError is a folder that fits several projects equally well.
type sharedFolderError struct {
	folder   string
	projects []*reliantv1.Project
}

func (e *sharedFolderError) Error() string {
	named := make([]string, len(e.projects))
	for i, p := range e.projects {
		named[i] = fmt.Sprintf("%q (id %s)", p.GetName(), p.GetId())
	}
	return fmt.Sprintf("%s is the folder of %d projects: %s. Pass the id of the one you mean",
		e.folder, len(named), strings.Join(named, ", "))
}

// localMachines is the ids the daemons of this computer were registered under,
// so that their checkouts are preferred over another machine's. Each daemon
// keeps its id in its data directory. An id from another server matches no
// checkout, so all of them are read.
func localMachines() map[string]bool {
	var dirs []string
	// A cloud machine's daemon keeps its data where this names, and its shells
	// inherit it.
	if dir := os.Getenv("DAEMON_DATA_DIR"); dir != "" { //nolint:forbidigo // set by the machine for its daemon; read only to recognise this machine
		dirs = append(dirs, dir)
	}
	if root, err := daemoninstance.InstancesDir(); err == nil {
		// <origin>/<account>/<workspace>/daemon-id.
		files, _ := filepath.Glob(filepath.Join(root, "*", "*", "*", bootstrap.DaemonIDFileName))
		for _, file := range files {
			dirs = append(dirs, filepath.Dir(file))
		}
	}
	machines := map[string]bool{}
	for _, dir := range dirs {
		if id := bootstrap.ReadDaemonID(dir); id != "" {
			machines[id] = true
		}
	}
	return machines
}
