package deploy

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// DatabaseBackupSettings is where a database on a cluster you run archives to.
type DatabaseBackupSettings struct {
	Backup *DatabaseBackup `json:"backup,omitempty"`
}

func (s DatabaseBackupSettings) apply(ctx *Context) {
	if s.Backup != nil {
		ctx.DatabaseBackup = s.Backup
	}
}

// renderScheduledBackup renders the base backups of a database that archives
// through the Barman Cloud plugin. immediate takes the first one without
// waiting for the schedule: until a base backup exists, the archived WAL
// restores nothing.
func renderScheduledBackup(name, schedule string, ctx Context) *unstructured.Unstructured {
	labels := map[string]any{}
	for k, v := range managedLabels(name, ctx.PartOf) {
		labels[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1",
		"kind":       "ScheduledBackup",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ctx.Namespace,
			"labels":    labels,
		},
		"spec": map[string]any{
			"schedule":            schedule,
			"immediate":           true,
			"cluster":             map[string]any{"name": name},
			"method":              "plugin",
			"pluginConfiguration": map[string]any{"name": barmanPluginName},
		},
	}}
}

// restoreServerName is the stream a restore reads: the source's own name unless
// the target says the source archives elsewhere.
func restoreServerName(source, override string) string {
	if override != "" {
		return override
	}
	return source
}
