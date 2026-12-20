-- Drops the one-current rules. No flag is restored: the rows M1 cleared stay cleared, and their
-- IDs stay in academic_current_flags_cleared (kept on purpose, so they can be restored by hand).
-- Running this down reopens the gap the indexes close; roll forward is the default (runbook).
DROP INDEX IF EXISTS uq_academic_terms_one_current;
DROP INDEX IF EXISTS uq_academic_years_one_current;
