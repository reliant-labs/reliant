package deploy

// DatabaseClusterSettings is what a database declares about a cluster you run:
// the half of Context that comes from the declaration rather than from a
// platform. Manifest extraction decodes it from the ManagedDatabase record's
// clusterSettings and applies it to the Context the database renders with.
//
// NONE OF IT IS IN ManagedDatabaseSpec. The spec is what a hosted user
// declares, and every value here names something only the owner of a cluster
// can choose: an image, a node pool, a bucket, a Secret.
//
// Each group of settings is its own embedded struct, so the groups stay
// independent of each other.
type DatabaseClusterSettings struct {
	DatabaseServerSettings
	DatabaseBackupSettings
	DatabaseRoleSettings
}

// Apply returns ctx with these settings on it. Settings that declare nothing
// leave ctx as it was.
func (s DatabaseClusterSettings) Apply(ctx Context) Context {
	s.DatabaseServerSettings.apply(&ctx)
	s.DatabaseBackupSettings.apply(&ctx)
	s.DatabaseRoleSettings.apply(&ctx)
	return ctx
}
