-- forge:backward-compatible — validates the widened CHECK; all previous source kinds remain accepted.
-- Validate separately from replacement so reads are not blocked by the scan.
ALTER TABLE memory_sources VALIDATE CONSTRAINT memory_sources_source_kind_check;

