// Package dbmask builds a masked copy of a postgres database: every row of the
// source, or a declared subset of them, copied into a NEW database with each
// column that may hold personal data replaced by a deterministic fake of the
// same shape.
//
// The pieces:
//
//   - [Inspect] reads the source's schema: the tables, columns, keys and
//     catalog comments (forge/pkg/schemadef) plus each column's postgres type
//     category, which decides what a column that declares nothing becomes.
//   - [Policy] is what the data owner declares on top of the migrations'
//     markers: the rule for unclassified columns, and per table which rows to
//     keep (`rows`, `where`) and a strategy per column. It is the Go form of
//     the KCL `DatabaseMasking` block on a managed database.
//   - [NewPlan] resolves every column to one [Strategy] and says who decided
//     it ([Classification]): a policy override beats a migration marker
//     (`forge:pii=<kind>`, `forge:public`, `forge:secret`), which beats the
//     type-driven default. A plan is pure: building one reads no rows, so a
//     linter or `forge db branch plan` can print the coverage of a policy
//     against a migrated shadow database.
//   - [Copy] executes a plan from a source into a target that already holds
//     the schema and none of the rows: one read-only REPEATABLE READ snapshot
//     of the source streamed through COPY, masked in this process, into one
//     transaction on the target.
//
// # Never mask in place
//
// Masking a database with UPDATE and then copying it physically leaks: the
// old tuple versions survive in heap pages and in WAL full-page images until
// vacuum reclaims them, and a physical copy (a base backup, a volume snapshot,
// CREATE DATABASE … TEMPLATE) carries them along. So this package never
// writes the source. It reads the source through a read-only transaction and
// writes masked values, and only masked values, into a different database
// whose tables it refuses to write when they already hold rows. A physical
// copy of the TARGET can then carry nothing unmasked.
//
// # Deterministic, format-preserving strategies
//
// Every masking strategy is a keyed HMAC-SHA256 of the value, so the same
// input masks to the same output everywhere in one copy: an email that
// appears in users.email and in invites.email masks to the same fake, a text
// key masked in a parent masks identically in the foreign keys that reference
// it, and joins and uniqueness hold. The key ([Options.Salt]) belongs to the
// copy and must never leave the environment that holds the source: anyone
// with it and a guessed input could confirm the guess. Outputs keep the shape
// of the input — an email stays an email at example.com, a phone number keeps
// its punctuation and digit count, a json document keeps its keys and
// structure — and never exceed a varchar(n) column's cap.
//
// Design: the database-branching design (forge:pii markers, masked bases for
// preview environments) in the platform-features round.
package dbmask
