package cli

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/obsbackend"
)

// rpcHostsAt reads the base declaration in isolation: a workload deleted by
// this change may still be serving until deployment. Never render base KCL in
// the proposed checkout, where its imports may already have changed.
func rpcHostsAt(ctx context.Context, dir, base, env string) (hosts []obsbackend.RPCHost, unread []string, err error) {
	if base == "" {
		return nil, nil, fmt.Errorf("the base commit is unknown")
	}
	tmp, err := os.MkdirTemp("", "forge-rpc-hosts-")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = root.Close() }()
	repoRoot, err := brGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, "git", "archive", "--format=tar", base)
	cmd.Dir = strings.TrimSpace(repoRoot)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	err = copyRPCHostTree(root, tar.NewReader(pipe))
	_ = pipe.Close()
	if waitErr := cmd.Wait(); err == nil {
		err = waitErr
	}
	if err != nil {
		return nil, nil, err
	}
	prefix, err := brGit(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, nil, err
	}
	projectDir := filepath.Join(tmp, filepath.FromSlash(strings.TrimSpace(prefix)))
	// Render directly, not through a context carrying the proposed render.
	e, err := RenderKCL(ctx, projectDir, env)
	if err != nil {
		return nil, nil, err
	}
	hosts = rpcHostsOf(e)
	rules := newRPCHostRules(projectDir)
	for i := range hosts {
		h := &hosts[i]
		// Evaluate base build contexts before deleting the snapshot. Do not
		// later rule out a base host using a proposed context's contents.
		if !rules.mayServe(*h, "internal/handlers") {
			h.Foreign = true
		}
		h.Context = ""
	}
	return hosts, rpcHostsUnread(e), nil
}

// copyRPCHostTree writes the archive of a commit into root. Its symbolic links
// are written last and must resolve inside it: one that leaves the commit's
// tree, dangles or loops is an error, so the render that follows, which knows
// nothing of root, cannot read a file the commit does not hold.
func copyRPCHostTree(root *os.Root, tr *tar.Reader) error {
	links := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return linkRPCHostTree(root, links)
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			continue // git archive records the commit in a global pax header
		case tar.TypeDir:
			if err := root.MkdirAll(h.Name, 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			links[h.Name] = h.Linkname
		case tar.TypeReg:
			if err := root.MkdirAll(filepath.Dir(h.Name), 0o755); err != nil {
				return err
			}
			f, err := root.OpenFile(h.Name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("cannot read base declaration with archive entry %q of type %d", h.Name, h.Typeflag)
		}
	}
}

func linkRPCHostTree(root *os.Root, links map[string]string) error {
	for link, target := range links {
		if err := root.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := root.Symlink(filepath.FromSlash(target), link); err != nil {
			return err
		}
	}
	for link, target := range links {
		// Follows the link, and refuses to leave root.
		if _, err := root.Stat(link); err != nil {
			return fmt.Errorf("the symbolic link %s does not lead to a file of the base commit (it points at %s): %w", link, target, err)
		}
	}
	return nil
}
