CREATE TABLE IF NOT EXISTS fee_structures (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    academic_year_id VARCHAR(64) NOT NULL,
    class_id VARCHAR(64),
    name VARCHAR(150) NOT NULL,
    fee_head_type VARCHAR(20) NOT NULL DEFAULT 'OTHER',
    amount NUMERIC(12,2) NOT NULL,
    cycle VARCHAR(20) NOT NULL DEFAULT 'TERMLY',
    due_day_offset INT NOT NULL DEFAULT 14,
    late_fine_type VARCHAR(20),
    late_fine_value NUMERIC(12,2) NOT NULL DEFAULT 0,
    late_fine_grace_days INT NOT NULL DEFAULT 0,
    early_bird_discount_percentage NUMERIC(5,2) NOT NULL DEFAULT 0,
    early_bird_discount_deadline_days INT NOT NULL DEFAULT 0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_fee_structures_school ON fee_structures(school_id);
CREATE INDEX IF NOT EXISTS idx_fee_structures_year_class ON fee_structures(school_id, academic_year_id, class_id);
CREATE INDEX IF NOT EXISTS idx_fee_structures_active ON fee_structures(school_id, is_active);

CREATE TABLE IF NOT EXISTS student_discounts (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    student_id VARCHAR(64) NOT NULL,
    name VARCHAR(150) NOT NULL,
    type VARCHAR(20) NOT NULL,
    value NUMERIC(12,2) NOT NULL,
    reason VARCHAR(20) NOT NULL DEFAULT 'OTHER',
    applicable_fee_head_type VARCHAR(20),
    academic_year_id VARCHAR(64),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_student_discounts_school ON student_discounts(school_id);
CREATE INDEX IF NOT EXISTS idx_student_discounts_student ON student_discounts(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_student_discounts_active ON student_discounts(school_id, is_active);

CREATE TABLE IF NOT EXISTS invoices (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    student_id VARCHAR(64) NOT NULL,
    student_name VARCHAR(200),
    class_id VARCHAR(64),
    class_name VARCHAR(100),
    section_id VARCHAR(64),
    section_name VARCHAR(100),
    guardian_name VARCHAR(200),
    guardian_phone VARCHAR(50),
    guardian_email VARCHAR(255),
    academic_year_id VARCHAR(64) NOT NULL,
    period_label VARCHAR(100) NOT NULL,
    issue_date DATE NOT NULL,
    due_date DATE NOT NULL,
    sub_total NUMERIC(12,2) NOT NULL DEFAULT 0,
    discount_total NUMERIC(12,2) NOT NULL DEFAULT 0,
    late_fine_total NUMERIC(12,2) NOT NULL DEFAULT 0,
    total_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    amount_paid NUMERIC(12,2) NOT NULL DEFAULT 0,
    amount_due NUMERIC(12,2) NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    cancelled_reason TEXT,
    cancelled_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_invoice_student_period UNIQUE (school_id, student_id, academic_year_id, period_label)
);

CREATE INDEX IF NOT EXISTS idx_invoices_school ON invoices(school_id);
CREATE INDEX IF NOT EXISTS idx_invoices_student ON invoices(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_invoices_class ON invoices(school_id, class_id);
CREATE INDEX IF NOT EXISTS idx_invoices_status ON invoices(school_id, status);
CREATE INDEX IF NOT EXISTS idx_invoices_due_date ON invoices(school_id, due_date);
CREATE INDEX IF NOT EXISTS idx_invoices_issue_date ON invoices(school_id, issue_date);

CREATE TABLE IF NOT EXISTS invoice_line_items (
    id VARCHAR(64) PRIMARY KEY,
    invoice_id VARCHAR(64) NOT NULL REFERENCES invoices(id) ON DELETE CASCADE,
    school_id VARCHAR(64) NOT NULL,
    fee_structure_id VARCHAR(64),
    fee_head_type VARCHAR(20) NOT NULL DEFAULT 'OTHER',
    description VARCHAR(255),
    amount NUMERIC(12,2) NOT NULL,
    discount_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    net_amount NUMERIC(12,2) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_invoice_line_items_invoice ON invoice_line_items(invoice_id);

CREATE TABLE IF NOT EXISTS payments (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    invoice_id VARCHAR(64) NOT NULL REFERENCES invoices(id) ON DELETE CASCADE,
    student_id VARCHAR(64) NOT NULL,
    amount NUMERIC(12,2) NOT NULL,
    mode VARCHAR(20) NOT NULL,
    transaction_ref VARCHAR(150),
    gateway_reference VARCHAR(150),
    status VARCHAR(20) NOT NULL DEFAULT 'RECORDED',
    received_by_user_id VARCHAR(64),
    notes TEXT,
    paid_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_payments_school ON payments(school_id);
CREATE INDEX IF NOT EXISTS idx_payments_invoice ON payments(school_id, invoice_id);
CREATE INDEX IF NOT EXISTS idx_payments_student ON payments(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_payments_paid_at ON payments(school_id, paid_at);
CREATE INDEX IF NOT EXISTS idx_payments_status ON payments(school_id, status);

CREATE TABLE IF NOT EXISTS fee_reminder_logs (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    invoice_id VARCHAR(64) NOT NULL REFERENCES invoices(id) ON DELETE CASCADE,
    channel VARCHAR(20) NOT NULL,
    sent_to_contact VARCHAR(255),
    triggered_by_user_id VARCHAR(64),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_fee_reminder_logs_invoice ON fee_reminder_logs(school_id, invoice_id);
