-- payroll-service's own database (ADR-007). The tables have the final shape they had in
-- member-service (member 000005 + 000007), so the I4-D1 copy moves rows unchanged, minus the foreign
-- keys to staff_members: a staff ID is checked through member-service when it is written, and a
-- deleted staff member's payslips stay (decision 016 Q6).

CREATE TABLE IF NOT EXISTS salary_structures (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    staff_id VARCHAR(64) NOT NULL,
    base_salary NUMERIC(12,2) NOT NULL,
    allowances JSONB NOT NULL DEFAULT '[]'::jsonb,
    deductions JSONB NOT NULL DEFAULT '[]'::jsonb,
    effective_from DATE NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_salary_structures_school ON salary_structures(school_id);
CREATE INDEX IF NOT EXISTS idx_salary_structures_staff ON salary_structures(school_id, staff_id);
CREATE INDEX IF NOT EXISTS idx_salary_structures_active ON salary_structures(school_id, staff_id, is_active);

CREATE TABLE IF NOT EXISTS payroll_runs (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    period_label VARCHAR(100) NOT NULL,
    period_start DATE NOT NULL,
    period_end DATE NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'DRAFT',
    generated_by_user_id VARCHAR(64),
    approved_by_user_id VARCHAR(64),
    approved_at TIMESTAMP WITH TIME ZONE,
    paid_at TIMESTAMP WITH TIME ZONE,
    total_gross_amount NUMERIC(14,2) NOT NULL DEFAULT 0,
    total_deductions NUMERIC(14,2) NOT NULL DEFAULT 0,
    total_net_amount NUMERIC(14,2) NOT NULL DEFAULT 0,
    staff_count INT NOT NULL DEFAULT 0,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_payroll_runs_school ON payroll_runs(school_id);
CREATE INDEX IF NOT EXISTS idx_payroll_runs_status ON payroll_runs(school_id, status);

-- A school must never have two active (not CANCELLED) payroll runs for the same days: each run pays
-- every staff member for its date range, so an overlap pays those days twice. The service checks
-- this under a lock; these constraints are the database guarantee. The label is unique per school
-- among active runs only, so a CANCELLED period can be run again under its own label.
CREATE UNIQUE INDEX IF NOT EXISTS uq_payroll_run_active_label
    ON payroll_runs (school_id, period_label)
    WHERE status <> 'CANCELLED';

-- No two active runs of one school may share a day (inclusive ranges, so Sep 1-30 and Sep 30-Oct 30
-- overlap). btree_gist provides the equality operator class for school_id.
CREATE EXTENSION IF NOT EXISTS btree_gist;
ALTER TABLE payroll_runs
    ADD CONSTRAINT ex_payroll_run_active_period
    EXCLUDE USING gist (
        school_id WITH =,
        daterange(period_start, period_end, '[]') WITH &&
    )
    WHERE (status <> 'CANCELLED');

CREATE TABLE IF NOT EXISTS payslips (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    payroll_run_id VARCHAR(64) NOT NULL REFERENCES payroll_runs(id) ON DELETE CASCADE,
    staff_id VARCHAR(64) NOT NULL,
    staff_name VARCHAR(200),
    employee_code VARCHAR(100),
    department VARCHAR(100),
    designation VARCHAR(100),
    period_label VARCHAR(100) NOT NULL,
    base_salary NUMERIC(12,2) NOT NULL DEFAULT 0,
    line_items JSONB NOT NULL DEFAULT '[]'::jsonb,
    unpaid_leave_days INT NOT NULL DEFAULT 0,
    gross_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    total_deductions NUMERIC(12,2) NOT NULL DEFAULT 0,
    total_additions NUMERIC(12,2) NOT NULL DEFAULT 0,
    net_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'DRAFT',
    bank_account_holder_name VARCHAR(200),
    bank_account_number VARCHAR(100),
    bank_name VARCHAR(150),
    disbursed_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_payslip_run_staff UNIQUE (payroll_run_id, staff_id)
);

CREATE INDEX IF NOT EXISTS idx_payslips_school ON payslips(school_id);
CREATE INDEX IF NOT EXISTS idx_payslips_run ON payslips(school_id, payroll_run_id);
CREATE INDEX IF NOT EXISTS idx_payslips_staff ON payslips(school_id, staff_id);
CREATE INDEX IF NOT EXISTS idx_payslips_status ON payslips(school_id, status);
