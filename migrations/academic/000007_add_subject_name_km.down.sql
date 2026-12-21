-- Drops the Khmer subject name. Every stored Khmer name is lost; roll forward is the default (runbook).
-- Run it by hand before starting an academic-service image older than 000007 (ADR-006 section 9, O-2).
ALTER TABLE subjects DROP COLUMN IF EXISTS name_km;
