package grantwriter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/reliant-labs/forge/pkg/secretaccess"
)

// The requests. Each handler checks, in order: that the caller was declared to
// ask, that every directory and mount named is one it may name, and then has
// pkg/secretaccess derive what to write.

func (s *Server) tenant(org, env string) error {
	if err := (secretaccess.Scope{Org: org, Env: env}).Validate(); err != nil {
		return invalid(err)
	}
	if s.cfg.EnvIDs == EnvIDsUUID && !uuidForm.MatchString(env) {
		return invalid(fmt.Errorf("env %q is not a UUID", env))
	}
	if slices.Contains(s.cfg.ReservedDirs, Dir{Org: org, Env: env}) {
		return forbidden("that directory is reserved")
	}
	return nil
}

func (s *Server) cluster(c *call, id string) error {
	c.note(slog.String("cluster", id))
	if !c.caller.Clusters {
		return forbidden("this caller was not declared to manage clusters")
	}
	if !secretaccess.ValidClusterID(id) {
		return invalid(fmt.Errorf("cluster id %q is not a plain identifier", id))
	}
	if slices.Contains(s.cfg.ReservedClusters, id) {
		return forbidden("that cluster's mount is reserved")
	}
	return nil
}

type written struct {
	Name     string `json:"name"`
	RolePath string `json:"role_path"`
}

// put writes the policy before the role, so a role never names a missing one.
func (s *Server) put(ctx context.Context, g secretaccess.Grant) (any, error) {
	if err := s.store.Write(ctx, g.Policy.Path(), g.Policy.Payload()); err != nil {
		return nil, err
	}
	if err := s.store.Write(ctx, g.RolePath, g.RoleData); err != nil {
		return nil, err
	}
	return written{Name: g.Policy.Name, RolePath: g.RolePath}, nil
}

// remove deletes the role first, so no new login can use the policy.
func (s *Server) remove(ctx context.Context, mount, name string) (any, error) {
	if err := s.store.Remove(ctx, "auth/"+mount+"/role/"+name); err != nil {
		return nil, err
	}
	if err := s.store.Remove(ctx, "sys/policies/acl/"+name); err != nil {
		return nil, err
	}
	return map[string]string{"name": name}, nil
}

type granted struct {
	Name   string         `json:"name"`
	Policy string         `json:"policy"`
	Role   map[string]any `json:"role,omitempty"`
}

func (s *Server) get(ctx context.Context, mount, name string) (any, error) {
	policy, err := s.store.Read(ctx, "sys/policies/acl/"+name)
	if storeStatus(err) == http.StatusNotFound {
		return nil, &refusal{http.StatusNotFound, "nothing is granted under " + name}
	}
	if err != nil {
		return nil, err
	}
	role, err := s.store.Read(ctx, "auth/"+mount+"/role/"+name)
	if err != nil && storeStatus(err) != http.StatusNotFound {
		return nil, err
	}
	text, _ := policy["policy"].(string)
	return granted{Name: name, Policy: text, Role: role}, nil
}

func (s *Server) putCluster(ctx context.Context, r *http.Request, c *call) (any, error) {
	id := r.PathValue("id")
	if err := s.cluster(c, id); err != nil {
		return nil, err
	}
	var req secretaccess.ClusterRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	req.ID = id
	mount, err := req.Mount()
	if err != nil {
		return nil, invalid(err)
	}
	c.note(slog.String("issuer", req.Issuer))
	if err := s.enable(ctx, mount); err != nil {
		return nil, err
	}
	if err := s.store.Write(ctx, mount.ConfigPath(), mount.ConfigPayload()); err != nil {
		return nil, err
	}
	return map[string]string{"mount": mount.Name()}, nil
}

// enable creates the mount unless it exists, including when another replica
// enabled it between the listing and the call.
func (s *Server) enable(ctx context.Context, mount secretaccess.Mount) error {
	have, err := s.store.AuthMounts(ctx)
	if err != nil || slices.Contains(have, mount.Name()) {
		return err
	}
	err = s.store.Do(ctx, http.MethodPost, mount.EnablePath(), mount.EnablePayload(), nil)
	if err == nil {
		return nil
	}
	if have, lerr := s.store.AuthMounts(ctx); lerr == nil && slices.Contains(have, mount.Name()) {
		return nil
	}
	return err
}

func (s *Server) getCluster(ctx context.Context, r *http.Request, c *call) (any, error) {
	id := r.PathValue("id")
	if err := s.cluster(c, id); err != nil {
		return nil, err
	}
	data, err := s.store.Read(ctx, secretaccess.Mount{Cluster: id}.ConfigPath())
	if storeStatus(err) == http.StatusNotFound {
		return nil, &refusal{http.StatusNotFound, "that cluster is not trusted"}
	}
	return data, err
}

func (s *Server) deleteCluster(ctx context.Context, r *http.Request, c *call) (any, error) {
	id := r.PathValue("id")
	if err := s.cluster(c, id); err != nil {
		return nil, err
	}
	name := secretaccess.MountName(id)
	if err := s.store.Remove(ctx, "sys/auth/"+name); err != nil {
		return nil, err
	}
	return map[string]string{"mount": name}, nil
}

func (s *Server) namespaceRead(c *call, req secretaccess.NamespaceReadRequest) error {
	c.note(slog.String("org", req.Org), slog.String("env", req.Env), slog.String("namespace", req.Namespace))
	if err := s.cluster(c, req.Cluster); err != nil {
		return err
	}
	return s.tenant(req.Org, req.Env)
}

func (s *Server) putNamespaceRead(ctx context.Context, r *http.Request, c *call) (any, error) {
	var req secretaccess.NamespaceReadRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	c.note(slog.Any("names", req.Names))
	if err := s.namespaceRead(c, req); err != nil {
		return nil, err
	}
	g, err := req.Grant(s.cfg.Layout)
	if err != nil {
		return nil, invalid(err)
	}
	return s.put(ctx, g)
}

// namespaceKey reads a namespace grant's key from the query, returning its
// mount and name.
func (s *Server) namespaceKey(r *http.Request, c *call) (mount, name string, err error) {
	q := r.URL.Query()
	req := secretaccess.NamespaceReadRequest{Org: q.Get("org"), Env: q.Get("env"), Cluster: q.Get("cluster"), Namespace: q.Get("namespace")}
	if err := s.namespaceRead(c, req); err != nil {
		return "", "", err
	}
	if req.Namespace == "" {
		return "", "", invalid(errors.New("namespace is required"))
	}
	scope := secretaccess.Scope{Org: req.Org, Env: req.Env}
	return secretaccess.MountName(req.Cluster), scope.PolicyName(req.Cluster, req.Namespace), nil
}

func (s *Server) getNamespaceRead(ctx context.Context, r *http.Request, c *call) (any, error) {
	mount, name, err := s.namespaceKey(r, c)
	if err != nil {
		return nil, err
	}
	return s.get(ctx, mount, name)
}

func (s *Server) deleteNamespaceRead(ctx context.Context, r *http.Request, c *call) (any, error) {
	mount, name, err := s.namespaceKey(r, c)
	if err != nil {
		return nil, err
	}
	return s.remove(ctx, mount, name)
}

func (s *Server) reader(r *http.Request, c *call) (secretaccess.Reader, error) {
	purpose := r.PathValue("purpose")
	c.note(slog.String("purpose", purpose))
	reader, ok := c.caller.reader(purpose)
	if !ok {
		return secretaccess.Reader{}, forbidden("this caller was not declared to grant that purpose")
	}
	return reader, nil
}

func (s *Server) putRead(ctx context.Context, r *http.Request, c *call) (any, error) {
	reader, err := s.reader(r, c)
	if err != nil {
		return nil, err
	}
	var req secretaccess.ReadRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	c.note(slog.String("org", req.Org), slog.String("env", req.Env), slog.Any("names", req.Names))
	if err := s.tenant(req.Org, req.Env); err != nil {
		return nil, err
	}
	g, err := req.Grant(s.cfg.Layout, reader)
	if err != nil {
		return nil, invalid(err)
	}
	return s.put(ctx, g)
}

// readKey is a declared read's grant name, from org, env and, for a reader of
// one name per grant, that name.
func (s *Server) readKey(r *http.Request, c *call) (string, error) {
	reader, err := s.reader(r, c)
	if err != nil {
		return "", err
	}
	q := r.URL.Query()
	org, env, secret := q.Get("org"), q.Get("env"), q.Get("name")
	c.note(slog.String("org", org), slog.String("env", env))
	if err := s.tenant(org, env); err != nil {
		return "", err
	}
	if reader.PerName() != (secret != "") || (secret != "" && !secretaccess.ValidName(secret)) {
		return "", invalid(errors.New("name is required, and only, for a reader of one name per grant"))
	}
	return secretaccess.ReadGrantName(reader.Purpose, org, env, secret), nil
}

func (s *Server) getRead(ctx context.Context, r *http.Request, c *call) (any, error) {
	name, err := s.readKey(r, c)
	if err != nil {
		return nil, err
	}
	return s.get(ctx, s.cfg.Layout.ReaderMount, name)
}

func (s *Server) deleteRead(ctx context.Context, r *http.Request, c *call) (any, error) {
	name, err := s.readKey(r, c)
	if err != nil {
		return nil, err
	}
	return s.remove(ctx, s.cfg.Layout.ReaderMount, name)
}

func copier(r *http.Request, c *call) (*Actor, string, error) {
	id := r.PathValue("id")
	c.note(slog.String("copy", id))
	if c.caller.Copy == nil {
		return nil, "", forbidden("this caller was not declared to copy")
	}
	return c.caller.Copy, id, nil
}

func (s *Server) putCopy(ctx context.Context, r *http.Request, c *call) (any, error) {
	actor, id, err := copier(r, c)
	if err != nil {
		return nil, err
	}
	var req secretaccess.CopyRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	req.ID = id
	c.note(slog.String("org", req.FromOrg), slog.String("to_org", req.ToOrg), slog.Any("envs", req.Envs))
	for from, to := range req.Envs {
		if err := s.tenant(req.FromOrg, from); err != nil {
			return nil, err
		}
		if err := s.tenant(req.ToOrg, to); err != nil {
			return nil, err
		}
	}
	g, err := req.Grant(s.cfg.Layout, actor.Subject, actor.Expires)
	if err != nil {
		return nil, invalid(err)
	}
	return s.put(ctx, g)
}

func (s *Server) getCopy(ctx context.Context, r *http.Request, c *call) (any, error) {
	_, id, err := copier(r, c)
	if err != nil {
		return nil, err
	}
	return s.get(ctx, s.cfg.Layout.ReaderMount, secretaccess.CopyGrantName(id))
}

func (s *Server) deleteCopy(ctx context.Context, r *http.Request, c *call) (any, error) {
	_, id, err := copier(r, c)
	if err != nil {
		return nil, err
	}
	return s.remove(ctx, s.cfg.Layout.ReaderMount, secretaccess.CopyGrantName(id))
}

func (s *Server) destroyer(c *call, org, env string) (*Actor, error) {
	c.note(slog.String("org", org), slog.String("env", env))
	if c.caller.Destroy == nil {
		return nil, forbidden("this caller was not declared to destroy")
	}
	return c.caller.Destroy, s.tenant(org, env)
}

func (s *Server) putDestroy(ctx context.Context, r *http.Request, c *call) (any, error) {
	var req secretaccess.DestroyRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	actor, err := s.destroyer(c, req.Org, req.Env)
	if err != nil {
		return nil, err
	}
	g, err := req.Grant(s.cfg.Layout, actor.Subject, actor.Expires)
	if err != nil {
		return nil, invalid(err)
	}
	return s.put(ctx, g)
}

func (s *Server) destroyKey(r *http.Request, c *call) (string, error) {
	q := r.URL.Query()
	if _, err := s.destroyer(c, q.Get("org"), q.Get("env")); err != nil {
		return "", err
	}
	return secretaccess.DestroyGrantName(q.Get("org"), q.Get("env")), nil
}

func (s *Server) getDestroy(ctx context.Context, r *http.Request, c *call) (any, error) {
	name, err := s.destroyKey(r, c)
	if err != nil {
		return nil, err
	}
	return s.get(ctx, s.cfg.Layout.ReaderMount, name)
}

func (s *Server) deleteDestroy(ctx context.Context, r *http.Request, c *call) (any, error) {
	name, err := s.destroyKey(r, c)
	if err != nil {
		return nil, err
	}
	return s.remove(ctx, s.cfg.Layout.ReaderMount, name)
}
