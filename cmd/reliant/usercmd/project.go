// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/errreason"
)

func newProjectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Manage Reliant projects",
		Long: `Create, list and delete Reliant projects.

A project is the unit of ownership a workflow run executes against. Every
'reliant workflow run' needs a project — use 'reliant project create' to mint
one (or let 'reliant workflow run --project-path' resolve it for you).`,
	}

	cmd.AddCommand(newProjectCreateCmd())
	cmd.AddCommand(newProjectListCmd())
	cmd.AddCommand(newProjectDeleteCmd())
	cmd.AddCommand(newProjectRestoreCmd())
	cmd.PersistentFlags().Bool("daemon-session", false, "Use this server's existing signed-in daemon account without widening its permissions")

	return cmd
}

func newProjectCreateCmd() *cobra.Command {
	var (
		name        string
		path        string
		description string
	)

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a project and print its ID",
		Long: `Creates a project via the Reliant cloud API and prints the new project ID.

If --name is omitted it defaults to the base name of --path. Creation is
idempotent by path: if a project already exists at --path, its existing ID is
printed instead of erroring, so this doubles as an "ensure project exists"
one-liner.

Targets --server (else RELIANT_SERVER_URL, else the default), authenticated by
RELIANT_TOKEN or the login 'reliant auth login' stored for that server.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			conn, err := cliconn.ResolveConnection(cmd)
			if err != nil {
				return err
			}
			client := NewProjectServiceClient(conn)

			absPath, err := filepath.Abs(path)
			if err != nil {
				return fmt.Errorf("resolving path: %w", err)
			}
			if name == "" {
				name = filepath.Base(absPath)
			}

			req := &reliantv1.CreateProjectRequest{Name: name, Path: absPath}
			if description != "" {
				req.Description = &description
			}

			resp, err := client.CreateProject(cmd.Context(), connect.NewRequest(req))
			if err != nil {
				// Idempotent-by-path: surface the existing project's ID instead
				// of failing, so re-runs and scripts stay a clean one-liner.
				if connect.CodeOf(err) == connect.CodeAlreadyExists {
					// The server's own answer first: it examined the folder.
					// A second checkout of a project the machine has
					// elsewhere is only that project, never another one
					// found by path.
					id, _, elsewhere := existingProject(err)
					var ferr error
					if id == "" || elsewhere {
						var found string
						found, ferr = findProjectIDByPath(cmd.Context(), client, absPath, "")
						if id != "" && found != id {
							found = ""
						}
						id = found
					}
					var shared *sharedFolderError
					if errors.As(ferr, &shared) && !elsewhere {
						return ferr
					}
					if ferr == nil && id != "" {
						fmt.Fprintf(cmd.ErrOrStderr(), "Project already exists at %s\n", absPath)
						fmt.Fprintln(cmd.OutOrStdout(), id)
						return nil
					}
				}
				return conn.Annotate(fmt.Errorf("creating project: %w", err))
			}

			fmt.Fprintln(cmd.OutOrStdout(), resp.Msg.GetProject().GetId())
			return nil
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Project name (defaults to the base name of --path)")
	cmd.Flags().StringVar(&path, "path", ".", "Project directory path")
	cmd.Flags().StringVar(&description, "description", "", "Optional project description")

	return cmd
}

func newProjectListCmd() *cobra.Command {
	var jsonOutput bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your projects",
		Long: `Lists the projects owned by the authenticated user.

Targets --server (else RELIANT_SERVER_URL, else the default), authenticated by
RELIANT_TOKEN or the login 'reliant auth login' stored for that server.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			conn, err := cliconn.ResolveConnection(cmd)
			if err != nil {
				return err
			}

			resp, err := NewProjectServiceClient(conn).ListProjects(cmd.Context(), connect.NewRequest(&reliantv1.ListProjectsRequest{}))
			if err != nil {
				return conn.Annotate(fmt.Errorf("listing projects: %w", err))
			}
			projects := resp.Msg.GetProjects()

			if jsonOutput {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				out := make([]map[string]string, 0, len(projects))
				for _, p := range projects {
					out = append(out, map[string]string{
						"id":   p.GetId(),
						"name": p.GetName(),
						"path": p.GetPath(),
					})
				}
				return enc.Encode(out)
			}

			if len(projects) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No projects found")
				return nil
			}

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tPATH")
			for _, p := range projects {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", p.GetId(), p.GetName(), p.GetPath())
			}
			return tw.Flush()
		},
	}

	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output in JSON format")

	return cmd
}

// projectDaemonLister is the slice of the ProjectService client that reads
// where projects are checked out; reliantv1connect.ProjectServiceClient
// satisfies it.
type projectDaemonLister interface {
	ListProjectDaemons(context.Context, *connect.Request[reliantv1.ListProjectDaemonsRequest]) (*connect.Response[reliantv1.ListProjectDaemonsResponse], error)
}

// CheckProjectOnDaemon refuses `workflow run --project-id --daemon` unless the
// project is checked out on that machine. Only --project-path looks a folder
// up, or attaches it, on the named machine; a project id names a project
// wherever it already is, so a run sent to a machine that does not hold it
// could only fail once it touched the project.
func CheckProjectOnDaemon(ctx context.Context, client projectDaemonLister, projectID, daemonID string) error {
	resp, err := client.ListProjectDaemons(ctx, connect.NewRequest(&reliantv1.ListProjectDaemonsRequest{}))
	if err != nil {
		return fmt.Errorf("checking that project %s is on machine %s: %w", projectID, daemonID, err)
	}
	for _, pd := range resp.Msg.GetProjectDaemons() {
		if pd.GetProjectId() != projectID || pd.GetDaemonId() != daemonID {
			continue
		}
		switch pd.GetInstallState() {
		case reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED,
			// Rows written before install_state existed read as installed.
			reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_UNSPECIFIED:
			return nil
		}
		return fmt.Errorf("project %s is not ready on machine %s (%s): wait for it to finish, or pass --project-path to attach the folder there",
			projectID, daemonID, pd.GetInstallState())
	}
	return fmt.Errorf("project %s is not on machine %s: pass --project-path with the folder on that machine (it is looked up or attached there), or drop --daemon to run on the project's own machine",
		projectID, daemonID)
}

// projectResolverClient is the narrow slice of the ProjectService client that
// project resolution needs. Declaring it locally keeps resolveProjectID unit
// testable with a small fake — reliantv1connect.ProjectServiceClient satisfies
// it directly.
type projectResolverClient interface {
	projectFolderLister
	CreateProject(context.Context, *connect.Request[reliantv1.CreateProjectRequest]) (*connect.Response[reliantv1.CreateProjectResponse], error)
}

// NewProjectServiceClient builds a ProjectService Connect client for the
// resolved connection — same server and same bearer as every other cloud
// command, so 'project list' and 'workflow run' can never disagree about which
// server they are talking to.
func NewProjectServiceClient(conn *cliconn.Connection) reliantv1connect.ProjectServiceClient {
	return reliantv1connect.NewProjectServiceClient(conn.HTTPClient(), conn.ServerURL)
}

// resolveProjectPathToID resolves a filesystem path to a project ID on the
// connection's server, creating the project if needed. This is the entry point
// 'workflow run --project-path' calls.
func resolveProjectPathToID(ctx context.Context, conn *cliconn.Connection, path string) (string, error) {
	return resolveProjectPathToIDOn(ctx, conn, path, "")
}

// findProjectPathToID is the ID of the caller's project at path, on any machine
// (findProjectIDByPath), "" when the folder is no project. Unlike resolveProjectPathToID it never creates one:
// for commands that only read, or act only on, a project that already exists.
func findProjectPathToID(ctx context.Context, conn *cliconn.Connection, path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving project path: %w", err)
	}
	return findProjectIDByPath(ctx, NewProjectServiceClient(conn), absPath, "")
}

// resolveProjectPathToIDOn is resolveProjectPathToID for the folder on one
// machine (daemonID; "" is the user's default machine): the project is found,
// attached or created there (CreateProjectRequest.daemon_id).
func resolveProjectPathToIDOn(ctx context.Context, conn *cliconn.Connection, path, daemonID string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving project path: %w", err)
	}
	return resolveProjectIDOn(ctx, NewProjectServiceClient(conn), absPath, daemonID)
}

// resolveProjectID maps an absolute path to a project ID: it returns the ID of
// an existing project at that path, or creates one and returns its ID.
//
// Create-then-find, not find-then-create. Asking the server first looks like a
// wasted round trip, but CreateProject is the only find-or-create authority
// that can see the daemon's filesystem — the CLI cannot stat a path that lives
// in a cloud workspace pod. Resolving by listing rows locally would hand back
// the id of a projects row whose directory has been deleted, and the run would
// bind to a phantom path, execute nothing, and report success. So every
// resolution goes through the server: AlreadyExists is the "found" answer, and
// by the time the server returns it, it has confirmed the directory is there.
// It also closes the find-then-create race that AlreadyExists existed to
// paper over.
func resolveProjectID(ctx context.Context, client projectResolverClient, absPath string) (string, error) {
	return resolveProjectIDOn(ctx, client, absPath, "")
}

// resolveProjectIDOn is resolveProjectID on the machine daemonID ("" is the
// user's default machine, as resolveProjectID).
func resolveProjectIDOn(ctx context.Context, client projectResolverClient, absPath, daemonID string) (string, error) {
	req := &reliantv1.CreateProjectRequest{Name: filepath.Base(absPath), Path: absPath}
	if daemonID != "" {
		req.DaemonId = &daemonID
	}
	resp, err := client.CreateProject(ctx, connect.NewRequest(req))
	if err == nil {
		return resp.Msg.GetProject().GetId(), nil
	}
	if connect.CodeOf(err) == connect.CodeAlreadyExists {
		id, machine, elsewhere := existingProject(err)
		switch {
		case elsewhere:
			return "", &otherCheckoutError{path: absPath, projectID: id, daemonID: machine, cause: err}
		case id != "":
			return id, nil
		}
		found, ferr := findProjectIDByPath(ctx, client, absPath, daemonID)
		var shared *sharedFolderError
		switch {
		case errors.As(ferr, &shared):
			return "", ferr
		case ferr == nil && found != "":
			return found, nil
		}
		return "", fmt.Errorf("project already exists at %s but could not be resolved to an ID (pass --project-id, from 'reliant project list'): %w", absPath, err)
	}
	return "", fmt.Errorf("resolving project for path %s: %w", absPath, err)
}

// existingProject reads CreateProject's AlreadyExists: the project's id, the
// machine examined (empty from older servers), and whether the project is on
// that machine at another path than the one asked for.
func existingProject(err error) (id, daemonID string, elsewhere bool) {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return "", "", false
	}
	id = ce.Meta().Get(errreason.ExistingProjectIDHeader)
	daemonID = ce.Meta().Get(errreason.ResolvedDaemonIDHeader)
	return id, daemonID, id != "" && ce.Meta().Get(svcerr.ReasonHeader) == errreason.ProjectCheckedOutElsewhere
}

// otherCheckoutError is a folder that is a checkout of a project the machine
// has at another path: a linked git worktree, or a second clone. The project's
// id alone would send a run to the project's own checkout, not to this folder,
// so a caller either finds the workspace the folder is (workspaceAt) or stops.
type otherCheckoutError struct {
	path, projectID, daemonID string
	cause                     error
}

func (e *otherCheckoutError) Error() string {
	return fmt.Sprintf("%s is another checkout of project %s (%v); pass --project-id %s to use the project's own checkout",
		e.path, e.projectID, e.cause, e.projectID)
}

func (e *otherCheckoutError) Unwrap() error { return e.cause }

// ResolveRunFolder is where `workflow run --project-path` runs: the project,
// and the workspace when the folder is one of the project's worktrees rather
// than its main checkout (nil then).
func ResolveRunFolder(ctx context.Context, projects projectResolverClient, worktrees worktreeClient, absPath, daemonID string) (string, *reliantv1.Worktree, error) {
	id, err := resolveProjectIDOn(ctx, projects, absPath, daemonID)
	var other *otherCheckoutError
	if !errors.As(err, &other) {
		return id, nil, err
	}
	if other.daemonID != "" {
		daemonID = other.daemonID
	}
	if daemonID == "" {
		return "", nil, fmt.Errorf("the server did not identify the machine for this folder; retry with --daemon: %w", err)
	}
	wt, werr := workspaceAt(ctx, worktrees, other.projectID, absPath, daemonID)
	if werr != nil {
		return "", nil, fmt.Errorf("finding the workspace at %s: %w", absPath, werr)
	}
	if wt == nil {
		return "", nil, fmt.Errorf("no workspace of the project is at this folder, so a run cannot use it: %w", err)
	}
	return other.projectID, wt, nil
}

// workspaceAt is the project's live workspace whose checkout is at absPath, on
// the resolved machine daemonID; nil when there is none.
func workspaceAt(ctx context.Context, client worktreeClient, projectID, absPath, daemonID string) (*reliantv1.Worktree, error) {
	list, err := listWorkspaces(ctx, client, projectID, false)
	if err != nil {
		return nil, err
	}
	paths := []string{filepath.Clean(absPath)}
	if real, err := filepath.EvalSymlinks(absPath); err == nil {
		paths = append(paths, real)
	}
	for _, wt := range list {
		if wt.GetPath() == "" || !slices.Contains(paths, filepath.Clean(wt.GetPath())) {
			continue
		}
		if daemonID == "" || wt.GetDaemonId() != daemonID {
			continue
		}
		return wt, nil
	}
	return nil, nil
}

// findProjectIDByPath returns the ID of the caller's project that is at absPath:
// a checkout of it, or its own path (projectOfFolder). Empty when none is.
// daemonID names the machine the folder is on; "" is this computer.
func findProjectIDByPath(ctx context.Context, client projectFolderLister, absPath, daemonID string) (string, error) {
	projects, err := listAllProjects(ctx, client)
	if err != nil {
		return "", err
	}
	machines := map[string]bool{daemonID: true}
	if daemonID == "" {
		machines = localMachines()
	}
	p, err := projectOfFolder(ctx, client, projects, absPath, machines, func(dir string) int {
		if filepath.Clean(dir) != absPath {
			return -1
		}
		return 0
	})
	return p.GetId(), err
}
