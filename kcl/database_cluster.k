# What a forge.ManagedDatabase declares about a cluster you run, as the
# `clusterSettings` of its forge.dev record. forge's manifest extraction decodes
# it into pkg/deploy.DatabaseClusterSettings and renders the database with it.
#
# The record is the only place it goes: it is not part of the database's spec, so
# nothing hosted and nothing in `output.databases` carries it (except the name
# of the Secret a server certificate's CA is read from, render.k
# _database_server_ca, which a reader of the database needs). A database that
# declares none of it has no `clusterSettings` key.

_database_cluster_settings = lambda db: any, bundle: Bundle -> {str:} {
    _database_server_settings(db) | _database_backup_settings(db, bundle) | _database_role_settings(db)
}
