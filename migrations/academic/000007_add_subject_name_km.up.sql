-- Khmer subject name (INC2-28, ADR-006 section 4, M-km). Additive: existing subjects read "" and keep
-- working; the length matches subjects.name and the service's 100-character rule.
ALTER TABLE subjects ADD COLUMN IF NOT EXISTS name_km VARCHAR(100) NOT NULL DEFAULT '';
