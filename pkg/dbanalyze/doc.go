// Package dbanalyze measures what SQL does on a real postgres — the locks a
// migration statement takes, the tables it rewrites or scans, how long it
// runs — on a DISPOSABLE database, and reports it as the
// `forge.db-analyze/v1` document `forge db analyze` prints.
//
// The pieces, for any pass that analyzes a target:
//
//   - [OpenSource] reads a dsn target (its marker, version, statistics and
//     schema_migrations) without writing to it; [CloneDatabase] copies it
//     into forge_analyze_<random> with CREATE DATABASE … TEMPLATE, and
//     [Clone.Close] drops the copy. The target itself is never written.
//   - [PrepareScratch] is a scratch target: pgtest's embedded postgres,
//     migrated with a base set of migrations from a cached template.
//   - [Open] starts a [Session] on the copy (or the scratch database): one
//     connection with statement_timeout / lock_timeout set.
//   - [SplitStatements] splits a SQL file the way postgres reads it.
//   - [AnalyzeMigrations] applies migrations as forge's migrator does — each
//     file in a transaction that commits, a statement that cannot be in one
//     on its own — measures each statement (pg_locks, pg_class.relfilenode,
//     pg_stat_xact_user_tables, wall time) and applies the rules. The
//     migrated schema stays in the copy for a later pass (EXPLAIN) until the
//     caller drops it.
//   - [AnalyzeQueries] is that later pass: it plans captured query shapes
//     (forge/pkg/querycapture) on the migrated copy with EXPLAIN
//     (GENERIC_PLAN) — as is, and with enable_seqscan off — and reports, per
//     table, whether an index serves the statement's filters, joins and
//     ORDER BY … LIMIT.
//   - [StatsSnapshot] is a database's catalog (tables, indexes with their
//     keys, foreign keys) and pg_stat_* counters as a plain value, read with
//     [Source.StatsSnapshot] (a read-only connection: production, through a
//     pg_monitor role), [ReadStatsSnapshot] (a pgx connection the caller
//     dialled with its own TLS config) or [Session.StatsSnapshot] (a clone,
//     a scratch database), or decoded from the JSON a sampler stored. [Advise] judges
//     one: foreign keys no index serves, indexes another makes redundant,
//     invalid indexes — and, over a window (since a baseline snapshot in
//     [AdviseOptions], else since the counters' reset), indexes nothing
//     read, large tables read in full over and over, slow statements
//     (pg_stat_statements, which a snapshot reads when the server loads
//     it) and tables thick with dead rows. Each finding carries a
//     [FindingAdvice] — table, index, columns, evidence, the SQL that
//     resolves it, and a fingerprint that names it across snapshots — so the
//     same rules serve a pre-merge check and a production sampler.
//   - [Source.ExplainHypothetical] and [Session.ExplainHypothetical] plan a
//     statement with and without indexes that do not exist: with hypopg
//     when the database has it (safe on production), else — on a
//     disposable database only — by building them in a transaction that is
//     rolled back.
//   - [Document] and its parts are the JSON document.
//
// Design: docs/proposals/db-analyze.md in the forge repository.
package dbanalyze
