# Where a database on a cluster you run archives to
# (pkg/deploy.DatabaseBackupSettings): the `backups` block of a
# forge.ManagedDatabase.

import regex

# CloudNativePG's cron has six fields, seconds first.
_DB_BACKUP_SCHEDULE_RE: str = r"^\S+( \S+){5}$"

schema DatabaseBackups:
    """Backups of a database on a cluster you run. Set on
    `ManagedDatabase.backups`: the instances archive their WAL continuously and
    a base backup is taken on `schedule`, both to `destination`, so the database
    can be restored to any moment in the retention window. The cluster must run
    the CloudNativePG operator and its Barman Cloud plugin.

        forge.ManagedDatabase {
            name = "orders"
            spec = {backup = {retentionDays = 14}}     # default 7
            backups = forge.DatabaseBackups {destination = "gs://acme-db-backups/prod"}
        }

      * `destination`: `gs://bucket/prefix` or `s3://bucket/prefix`. The
        database's name is appended. Give each env its own prefix: two clusters
        cannot archive into one.
      * `gs://` signs in with the instances' workload identity: grant the
        ServiceAccount CloudNativePG names after the database write access to
        the bucket. `service_account_annotations` are put on it, for a cloud
        that reads the account to act as from there.
      * `s3://` reads `credentials_secret`: a Secret in the database's
        namespace with keys ACCESS_KEY_ID and ACCESS_SECRET_KEY.
        `endpoint_url` points at an S3-compatible store.
      * `schedule`: when base backups run, six fields with seconds first.
        Default 02:00 UTC daily. One more is taken as soon as the schedule is
        created. Turning backups on for a database that is already running
        restarts its instances to add the plugin, and that first backup can
        fail while they do: check that one completed.
      * `server_name`: the stream to archive under, default the database's
        name (`<name>-restored` when `spec.restore` is set). CloudNativePG
        refuses a stream that already holds another cluster's WAL, so a second
        restore in place needs a new one.
      * `restore_server_name`: the stream `spec.restore` reads, default the
        source database's name. Set it when the source archives under another.

    Removing the block stops nothing by itself: the ScheduledBackup and
    ObjectStore stay in the cluster until deleted."""
    destination: str
    schedule: str = "0 0 2 * * *"
    credentials_secret?: str
    endpoint_url?: str
    service_account_annotations?: {str:str}
    server_name?: str
    restore_server_name?: str

    check:
        regex.match(destination, r"^(gs|s3)://[^\s/]+(/\S*)?$"), \
            "DatabaseBackups.destination '${destination}' must be gs://bucket/prefix or s3://bucket/prefix"
        not destination.startswith("s3://") or credentials_secret, \
            "DatabaseBackups.destination '${destination}' needs credentials_secret: a Secret holding ACCESS_KEY_ID and ACCESS_SECRET_KEY"
        not destination.startswith("gs://") or not (credentials_secret or endpoint_url), \
            "DatabaseBackups.destination '${destination}' signs in with workload identity: drop credentials_secret and endpoint_url"
        regex.match(schedule, _DB_BACKUP_SCHEDULE_RE), \
            "DatabaseBackups.schedule '${schedule}' needs six fields, seconds first: \"0 0 2 * * *\" is 02:00 daily"
        not server_name or server_name != restore_server_name, \
            "DatabaseBackups.server_name '${server_name}' is the stream the restore reads: a restored database archives under a new one"

_database_backup_settings = lambda db: any, bundle: Bundle -> {str:} {
    _b = db.backups
    {
        "backup": {k: v for k, v in {
            "bucket": _b.destination.rstrip("/")
            "schedule": _b.schedule
            "retentionPolicy": "7d"
            "credentialSecret": _b.credentials_secret if _b.credentials_secret else Undefined
            "endpointURL": _b.endpoint_url if _b.endpoint_url else Undefined
            "serviceAccountAnnotations": _b.service_account_annotations if _b.service_account_annotations else Undefined
            "serverName": _b.server_name if _b.server_name else Undefined
            "restoreServerName": _b.restore_server_name if _b.restore_server_name else Undefined
        } if v != Undefined}
    } if _b else {}
}
