-- forge:backward-compatible — a nullable column with no default; the previous release neither reads nor writes it, and its upsert names its columns, so it leaves the value as it is.

-- catalog_changed_at is when the CONTENT of this machine's synced workflows
-- or presets last changed, by the server's clock.
-- pushed_at moves on every push, the same files uploaded again included, so
-- it cannot say which of two machines holds the newer files. A machine pool
-- whose members are split evenly between two catalogs reads this one
-- (machinepool.ExpectedCatalog). NULL: not known, a row last written by a
-- release without this column. The pool then reads pushed_at, the latest the
-- files can have changed, and the machine's next push fills the column in.
ALTER TABLE project_machine_catalogs ADD COLUMN catalog_changed_at timestamptz;
