// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// orgs is control-plane's membership, in memory: org → person → role
// ("owner", "admin" or "member"), and person → default org.
type orgs struct {
	mu       sync.Mutex
	roles    map[string]map[string]string
	defaults map[string]string
}

func (o *orgs) setDefault(user, org string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.defaults[user] = org
}

// DefaultOrg implements authz's default-org lookup. It answers whatever was
// set, member or not, as a stale answer might.
func (o *orgs) DefaultOrg(_ context.Context, user string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.defaults[user], nil
}

func (o *orgs) set(org, user, role string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.roles[org] == nil {
		o.roles[org] = map[string]string{}
	}
	o.roles[org][user] = role
}

func (o *orgs) role(user, org string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.roles[org][user]
}

// IsMember implements authz.Membership.
func (o *orgs) IsMember(_ context.Context, user, org string) (bool, bool, error) {
	return o.role(user, org) != "", true, nil
}

// RoleFresh implements authz's role lookup.
func (o *orgs) RoleFresh(_ context.Context, user, org string) (string, bool, error) {
	return o.role(user, org), true, nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// world is one database with the people, orgs, projects and chats a test
// spells out, and the memory service over it.
type world struct {
	t     *testing.T
	env   *storetest.Env
	svc   memory.Service
	orgs  *orgs
	clock *clock
	seq   int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	env := storetest.New(t)
	o := &orgs{roles: map[string]map[string]string{}, defaults: map[string]string{}}
	c := &clock{t: time.Now()}
	w := &world{t: t, env: env, orgs: o, clock: c}
	svc, err := memory.New(memory.Deps{DB: env.ORM, Now: c.now, NewID: w.id})
	require.NoError(t, err)
	w.svc = svc
	return w
}

func (w *world) id() string {
	w.seq++
	return "id-" + time.Now().Format("150405") + "-" + itoa(w.seq)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	_, err := w.env.SQL.Exec(q, args...)
	require.NoError(w.t, err, q)
}

// person is a context acting as a signed-in person; agent as software (an
// agent's run).
func (w *world) person() context.Context {
	return authz.WithCredentialKind(authz.WithMembership(context.Background(), w.orgs), authz.CredentialKindPerson)
}

func (w *world) agent() context.Context {
	return authz.WithCredentialKind(authz.WithMembership(context.Background(), w.orgs), authz.CredentialKindSoftware)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// project writes a project; shared makes it visible to its org; remote is
// its git remote ("" for none).
func (w *world) project(id, owner, org string, shared bool, remote string) {
	vis := any(nil)
	if shared {
		vis = "org"
	}
	w.exec(`INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active, org_id, visibility, remote_url)
		VALUES ($1, $1, '/srv/' || $1, $2, true, now(), now(), now(), $3, $4, $5)`, id, owner, nilIfEmpty(org), vis, nilIfEmpty(remote))
}

// chat writes a chat on project with one thread, id+"-t".
func (w *world) chat(id, owner, project, org string, shared bool) {
	vis := any(nil)
	if shared {
		vis = "org"
	}
	w.exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active, org_id, visibility)
		VALUES ($1, $1, $2, $3, now(), now(), now(), $4, $5)`, id, project, owner, nilIfEmpty(org), vis)
	w.exec(`INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1 || '-t', $1, 'main', now())`, id)
}

func (w *world) share(chat string) {
	w.exec(`UPDATE chats SET visibility = 'org' WHERE id = $1`, chat)
}

func (w *world) grant(chat, user, role string) {
	w.exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ($1, $2, $3, 'owner')`, chat, user, role)
}

// fact is one row of memory_items, written as the schema stores it.
type fact struct {
	scope, ns, owner, org, project, repo string
	subject, body                        string
	kind, author, status, approvedBy     string
}

func (w *world) fact(f fact) string {
	w.t.Helper()
	id := w.id()
	if f.ns == "" {
		f.ns = "general"
	}
	if f.kind == "" {
		f.kind = "fact"
	}
	if f.author == "" {
		f.author = "agent"
	}
	if f.status == "" {
		f.status = "active"
	}
	if f.body == "" {
		f.body = f.subject
	}
	approvedAt := any(nil)
	if f.approvedBy != "" {
		approvedAt = time.Now()
	}
	w.exec(`INSERT INTO memory_items (id, scope, namespace, owner_user_id, org_id, project_id, repo_key, kind, subject, body,
		status, author_kind, approved_by, approved_at, content_hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		id, f.scope, f.ns, f.owner, nilIfEmpty(f.org), nilIfEmpty(f.project), nilIfEmpty(f.repo), f.kind, f.subject, f.body,
		f.status, f.author, nilIfEmpty(f.approvedBy), approvedAt, memory.ContentHash(f.subject, f.body))
	return id
}

func subjects(ms []*memory.Memory) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Subject)
	}
	slices.Sort(out)
	return out
}

// recall is what actor's recall in chat finds for query.
func (w *world) recall(ctx context.Context, actor, chat, query string, ns ...string) []string {
	w.t.Helper()
	req := memory.RecallRequest{ActorUserID: actor, ChatID: chat, Query: query}
	if chat != "" {
		req.ThreadID = chat + "-t"
	}
	if len(ns) > 0 {
		req.Namespaces = ns
	}
	res, err := w.svc.Recall(ctx, req)
	require.NoError(w.t, err)
	return subjects(res.Memories)
}

// list is what actor's Memory page lists (project "" for every project).
func (w *world) list(ctx context.Context, actor, project string) []string {
	w.t.Helper()
	res, err := w.svc.ListMemories(ctx, memory.ListRequest{ActorUserID: actor, ProjectID: project})
	require.NoError(w.t, err)
	return subjects(res.Memories)
}
