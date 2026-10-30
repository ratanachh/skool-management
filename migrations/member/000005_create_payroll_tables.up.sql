ALTER TABLE staff_members
    ADD COLUMN IF NOT EXISTS bank_account_holder_name VARCHAR(200),
    ADD COLUMN IF NOT EXISTS bank_account_number VARCHAR(100),
    ADD COLUMN IF NOT EXISTS bank_name VARCHAR(150);

CREATE TABLE IF NOT EXISTS salary_structures (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    staff_id VARCHAR(64) NOT NULL REFERENCES staff_members(id) ON DELETE CASCADE,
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
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_payroll_run_period UNIQUE (school_id, period_label)
);

CREATE INDEX IF NOT EXISTS idx_payroll_runs_school ON payroll_runs(school_id);
CREATE INDEX IF NOT EXISTS idx_payroll_runs_status ON payroll_runs(school_id, status);

CREATE TABLE IF NOT EXISTS payslips (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    payroll_run_id VARCHAR(64) NOT NULL REFERENCES payroll_runs(id) ON DELETE CASCADE,
    staff_id VARCHAR(64) NOT NULL REFERENCES staff_members(id) ON DELETE CASCADE,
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
