// Package scripts_test rehearses scripts/split-copy.sh, the v0.4.0 data move (ADR-007 §2, row
// I4-D1), on a throwaway Postgres container: a v0.3.1 schema with seeded data, the upgrade to this
// tree's migrations, the copy and verify, a deliberate loss that verify must catch, and both
// rollbacks. It never touches a skool_* or deployments_* database.
package scripts_test

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	billingDomain "github.com/ratanachh/skool-management/internal/billing/domain"
	billingInfra "github.com/ratanachh/skool-management/internal/billing/infrastructure"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/migrations/billing"
	"github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/migrations/payroll"
	"github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

const (
	// The last migration of member's and tenant's databases in v0.3.1.
	memberV031 = 10
	tenantV031 = 13

	rehearsalSchools        = 40
	rehearsalStaffPerSchool = 60
	rehearsalPassword       = `p@ss:w/rd%\"x`
	rehearsalMonths         = 12
)

var (
	payrollTables = []string{"salary_structures", "payroll_runs", "payslips"}
	billingTables = []string{"subscription_plans", "coupons", "tenant_subscriptions", "platform_invoices", "platform_invoice_line_items", "platform_payments"}
)

// rehearsal is one Postgres server holding the four databases of the move, as in production.
type rehearsal struct {
	t         *testing.T
	ctx       context.Context
	container *tcpostgres.PostgresContainer
	hostURL   map[string]string // database -> URL from the test host
	inURL     map[string]string // database -> URL from inside the container (what the script gets)
	pools     map[string]*pgxpool.Pool
}

func newRehearsal(t *testing.T) *rehearsal {
	t.Helper()
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("admin"), tcpostgres.WithUsername("rehearsal"), tcpostgres.WithPassword(rehearsalPassword),
		testcontainers.WithWaitStrategy(testutil.PostgresReady()),
	)
	if err != nil {
		testutil.DockerUnavailable(t, testutil.PostgresStartError(err))
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	// The password needs escaping in a URL; the script must decode it.
	hostPort, err := pg.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	dbURL := func(host string, db string) string {
		u := url.URL{Scheme: "postgres", User: url.UserPassword("rehearsal", rehearsalPassword), Host: host, Path: "/" + db, RawQuery: "sslmode=disable"}
		return u.String()
	}
	admin, err := pgxpool.New(ctx, dbURL(hostPort, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	r := &rehearsal{t: t, ctx: ctx, container: pg, hostURL: map[string]string{}, inURL: map[string]string{}, pools: map[string]*pgxpool.Pool{}}
	for _, name := range []string{"member", "tenant", "payroll", "billing"} {
		db := "rehearsal_" + name
		if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %q", db)); err != nil {
			t.Fatal(err)
		}
		r.hostURL[name] = dbURL(hostPort, db)
		r.inURL[name] = dbURL("localhost:5432", db)
	}
	if err := pg.CopyFileToContainer(ctx, "split-copy.sh", "/rehearsal/scripts/split-copy.sh", 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rehearsal) pool(name string) *pgxpool.Pool {
	r.t.Helper()
	if p, ok := r.pools[name]; ok {
		return p
	}
	p, err := pgxpool.New(r.ctx, r.hostURL[name])
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(p.Close)
	r.pools[name] = p
	return p
}

func (r *rehearsal) exec(name string, sql string, args ...any) {
	r.t.Helper()
	if _, err := r.pool(name).Exec(r.ctx, sql, args...); err != nil {
		r.t.Fatalf("%s: %v", name, err)
	}
}

func (r *rehearsal) count(name string, sql string) int {
	r.t.Helper()
	var n int
	if err := r.pool(name).QueryRow(r.ctx, sql).Scan(&n); err != nil {
		r.t.Fatalf("%s: %s: %v", name, sql, err)
	}
	return n
}

// migrateTo applies the embedded migrations up to version (0 = all), as the service would on boot.
func (r *rehearsal) migrateTo(name string, files fs.FS, version uint) {
	r.t.Helper()
	src, err := iofs.New(files, ".")
	if err != nil {
		r.t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, r.hostURL[name])
	if err != nil {
		r.t.Fatal(err)
	}
	defer m.Close()
	if version == 0 {
		err = m.Up()
	} else {
		err = m.Migrate(version)
	}
	if err != nil && !errors.Is(err, migrate.ErrNoChange) {
		r.t.Fatalf("migrate %s: %v", name, err)
	}
}

// run runs split-copy.sh in the container with the four URLs in its environment and returns its
// exit code, output and wall time.
func (r *rehearsal) run(extraEnv []string, args ...string) (int, string, time.Duration) {
	r.t.Helper()
	env := extraEnv
	for _, name := range []string{"member", "tenant", "payroll", "billing"} {
		key := strings.ToUpper(name) + "_DATABASE_URL="
		overridden := false
		for _, e := range extraEnv {
			overridden = overridden || strings.HasPrefix(e, key)
		}
		if !overridden {
			env = append(env, key+r.inURL[name])
		}
	}
	started := time.Now()
	code, reader, err := r.container.Exec(r.ctx, append([]string{"bash", "/rehearsal/scripts/split-copy.sh"}, args...),
		tcexec.Multiplexed(), tcexec.WithEnv(env))
	if err != nil {
		r.t.Fatal(err)
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		r.t.Fatal(err)
	}
	return code, string(out), time.Since(started)
}

func (r *rehearsal) mustRun(args ...string) (string, time.Duration) {
	r.t.Helper()
	code, out, took := r.run(nil, args...)
	if code != 0 {
		r.t.Fatalf("split-copy %v: exit %d\n%s", args, code, out)
	}
	return out, took
}

// rows reads every row of a table as JSON in ID order: the independent zero-loss check (it does
// not use the script's verify).
func (r *rehearsal) rows(name string, table string) []string {
	r.t.Helper()
	q := fmt.Sprintf("SELECT to_jsonb(t)::text FROM public.%s t ORDER BY t.id COLLATE \"C\"", table)
	switch table {
	case "schools":
		q = "SELECT jsonb_build_array(tenant_id, name, subdomain)::text FROM public.schools ORDER BY tenant_id COLLATE \"C\""
	case "schools@":
		q = "SELECT (extract(epoch FROM source_event_at) * 1000000)::bigint::text FROM public.schools ORDER BY tenant_id COLLATE \"C\""
	case "tenants->schools":
		q = "SELECT jsonb_build_array(id, name, subdomain)::text FROM public.tenants ORDER BY id COLLATE \"C\""
	case "tenants->schools@":
		q = "SELECT (extract(epoch FROM COALESCE(updated_at, created_at, 'epoch'::timestamptz)) * 1000000)::bigint::text FROM public.tenants ORDER BY id COLLATE \"C\""
	}
	rows, err := r.pool(name).Query(r.ctx, q)
	if err != nil {
		r.t.Fatalf("%s.%s: %v", name, table, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		r.t.Fatal(err)
	}
	return out
}

// snapshot is every moved row of the old and new databases.
func (r *rehearsal) snapshot() map[string][]string {
	r.t.Helper()
	snap := map[string][]string{}
	for _, table := range payrollTables {
		snap["member."+table] = r.rows("member", table)
		snap["payroll."+table] = r.rows("payroll", table)
	}
	for _, table := range billingTables {
		snap["tenant."+table] = r.rows("tenant", table)
		snap["billing."+table] = r.rows("billing", table)
	}
	snap["tenant.tenants->schools"] = r.rows("tenant", "tenants->schools")
	snap["tenant.tenants->schools@"] = r.rows("tenant", "tenants->schools@")
	snap["billing.schools"] = r.rows("billing", "schools")
	snap["billing.schools@"] = r.rows("billing", "schools@")
	return snap
}

func sameRows(t *testing.T, label string, want []string, got []string) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("%s: %d rows, want %d", label, len(got), len(want))
	}
	for i := range want {
		if want[i] != got[i] {
			t.Fatalf("%s: row %d differs", label, i)
		}
	}
}

// assertMoved proves zero loss: every new table equals its old one, row for row. Billing's schools
// carry each tenant's name and subdomain, as of the tenant row or of a newer event billing-service's
// consumer stored (never older); it returns how many are from such newer events.
func assertMoved(t *testing.T, snap map[string][]string) int {
	t.Helper()
	for _, table := range payrollTables {
		sameRows(t, "payroll."+table, snap["member."+table], snap["payroll."+table])
	}
	for _, table := range billingTables {
		sameRows(t, "billing."+table, snap["tenant."+table], snap["billing."+table])
	}
	sameRows(t, "billing.schools", snap["tenant.tenants->schools"], snap["billing.schools"])
	newer := 0
	for i, at := range snap["billing.schools@"] {
		var got, want int64
		if _, err := fmt.Sscan(at, &got); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Sscan(snap["tenant.tenants->schools@"][i], &want); err != nil {
			t.Fatal(err)
		}
		if got < want {
			t.Fatalf("billing.schools: row %d is older than its tenant row", i)
		}
		if got > want {
			newer++
		}
	}
	return newer
}

func assertUntouched(t *testing.T, before map[string][]string, after map[string][]string) {
	t.Helper()
	for key, rows := range before {
		if strings.HasPrefix(key, "member.") || strings.HasPrefix(key, "tenant.") {
			sameRows(t, key+" (old table, must be untouched)", rows, after[key])
		}
	}
}

// seedV031 fills member's and tenant's v0.3.1 schema the way v0.3.1 would: schools, staff, salary
// structures, a year of payroll runs and payslips, subscriptions, invoices, line items and
// payments. Some values carry quotes, tabs, backslashes, newlines, non-Latin text and NULLs, which
// a copy must keep byte for byte.
func (r *rehearsal) seedV031() {
	r.t.Helper()
	r.exec("tenant", `
		INSERT INTO tenants (id, name, subdomain, email, trial_ends_at, created_at, updated_at)
		SELECT 'school-' || lpad(g::text, 4, '0'),
		       CASE WHEN g = 1 THEN E'O''Brien "Academy"\tសាលា\\ \nNorth' ELSE 'School ' || g END,
		       'school' || g, 'admin' || g || '@example.test', now() + interval '30 days',
		       now() - g * interval '1 day',
		       now() - g * interval '1 hour'
		FROM generate_series(1, $1::int) g`, rehearsalSchools)
	r.exec("tenant", `
		INSERT INTO coupons (id, code, type, value, description, max_redemptions)
		VALUES ('coupon-1', 'WELCOME10', 'PERCENTAGE', 10, E'ten\tpercent', 100),
		       ('coupon-2', 'FLAT50', 'FIXED_AMOUNT', 50.55, NULL, 0)`)
	r.exec("tenant", `
		INSERT INTO tenant_subscriptions (id, tenant_id, plan_id, coupon_id, status, credit_balance,
		       current_period_start, current_period_end)
		SELECT 'sub-' || g, 'school-' || lpad(g::text, 4, '0'),
		       (ARRAY['plan-starter-monthly', 'plan-growth-monthly', 'plan-public-pro'])[1 + g % 3],
		       CASE WHEN g % 5 = 0 THEN 'coupon-1' END, 'ACTIVE', (g % 7) * 1.25,
		       date_trunc('month', now()), date_trunc('month', now()) + interval '1 month'
		FROM generate_series(1, $1::int) g`, rehearsalSchools)
	r.exec("tenant", `
		INSERT INTO platform_invoices (id, subscription_id, tenant_id, tenant_name, period_label, issue_date, due_date,
		       status, sub_total, discount_total, total_amount, amount_paid, amount_due)
		SELECT 'inv-' || g || '-' || m, 'sub-' || g, 'school-' || lpad(g::text, 4, '0'), 'School ' || g,
		       to_char(date '2026-01-01' + (m - 1) * interval '1 month', 'YYYY-MM'),
		       date '2026-01-01' + (m - 1) * interval '1 month', date '2026-01-15' + (m - 1) * interval '1 month',
		       CASE WHEN m < 12 THEN 'PAID' ELSE 'OPEN' END, 100 + g + m * 0.01, 0, 100 + g + m * 0.01,
		       CASE WHEN m < 12 THEN 100 + g + m * 0.01 ELSE 0 END, CASE WHEN m < 12 THEN 0 ELSE 100 + g + m * 0.01 END
		FROM generate_series(1, $1::int) g, generate_series(1, $2::int) m`, rehearsalSchools, rehearsalMonths)
	r.exec("tenant", `
		INSERT INTO platform_invoice_line_items (id, invoice_id, position, description, amount, discount_amount, net_amount)
		SELECT i.id || '-l' || p, i.id, p, CASE WHEN p = 1 THEN 'Students' ELSE 'Storage' END,
		       i.sub_total / 2, 0, i.sub_total / 2
		FROM platform_invoices i, generate_series(1, 2) p`)
	r.exec("tenant", `
		INSERT INTO platform_payments (id, invoice_id, tenant_id, amount, mode, status, paid_at, transaction_ref)
		SELECT 'pay-' || i.id, i.id, i.tenant_id, i.amount_paid, 'BANK_TRANSFER', 'COMPLETED', i.issue_date + 3, 'tx-' || i.id
		FROM platform_invoices i WHERE i.status = 'PAID'`)
	r.exec("member", `
		INSERT INTO staff_members (id, school_id, employee_code, first_name, last_name, email)
		SELECT 'staff-' || s || '-' || n, 'school-' || lpad(s::text, 4, '0'), 'E' || n,
		       CASE WHEN n = 1 THEN E'Sok\\"' ELSE 'First' || n END, 'Last' || n, 'staff' || n || '@school' || s || '.test'
		FROM generate_series(1, $1::int) s, generate_series(1, $2::int) n`, rehearsalSchools, rehearsalStaffPerSchool)
	r.exec("member", `
		INSERT INTO salary_structures (id, school_id, staff_id, base_salary, effective_from, allowances, deductions, is_active)
		SELECT 'sal-' || m.id, m.school_id, m.id, 800 + (random() * 1000)::numeric(12,2), date '2025-01-01',
		       jsonb_build_array(jsonb_build_object('name', 'Transport', 'amount', 25.5)), '[]'::jsonb, true
		FROM staff_members m`)
	r.exec("member", `
		INSERT INTO payroll_runs (id, school_id, period_label, period_start, period_end, status, staff_count,
		       total_gross_amount, total_deductions, total_net_amount, approved_at, paid_at)
		SELECT 'run-' || s || '-' || m, 'school-' || lpad(s::text, 4, '0'),
		       to_char(date '2026-01-01' + (m - 1) * interval '1 month', 'Mon YYYY'),
		       date '2026-01-01' + (m - 1) * interval '1 month',
		       (date '2026-01-01' + m * interval '1 month' - interval '1 day')::date,
		       CASE WHEN m < 12 THEN 'PAID' ELSE 'DRAFT' END, $2::int, 0, 0, 0,
		       CASE WHEN m < 12 THEN now() END, CASE WHEN m < 12 THEN now() END
		FROM generate_series(1, $1::int) s, generate_series(1, $3::int) m`, rehearsalSchools, rehearsalStaffPerSchool, rehearsalMonths)
	r.exec("member", `
		INSERT INTO payslips (id, payroll_run_id, school_id, staff_id, period_label, staff_name, employee_code,
		       base_salary, gross_amount, total_deductions, total_additions, net_amount, line_items,
		       bank_name, bank_account_number, bank_account_holder_name, status)
		SELECT 'slip-' || r.id || '-' || m.id, r.id, r.school_id, m.id, r.period_label, m.first_name || ' ' || m.last_name,
		       m.employee_code, s.base_salary, s.base_salary + 25.5, 12.34, 25.5, s.base_salary + 13.16,
		       '[{"label": "Transport", "amount": 25.5}]'::jsonb,
		       E'ABA\tBank', '000-' || m.id, m.first_name, r.status
		FROM payroll_runs r JOIN staff_members m ON m.school_id = r.school_id JOIN salary_structures s ON s.staff_id = m.id`)
	r.exec("member", `
		UPDATE payroll_runs r SET total_gross_amount = p.gross, total_deductions = p.ded, total_net_amount = p.net
		FROM (SELECT payroll_run_id, sum(gross_amount) gross, sum(total_deductions) ded, sum(net_amount) net
		      FROM payslips GROUP BY payroll_run_id) p WHERE p.payroll_run_id = r.id`)
	// Events v0.3.1 published before the window; the drained-outbox check must accept them.
	r.exec("member", `INSERT INTO outbox_events (id, tenant_id, event_type, subject, payload, occurred_at, published_at)
		VALUES (gen_random_uuid(), 'school-0001', 'payroll.run.paid.v1', 'skool.payroll.run.paid.v1', '{}', now(), now())`)
	r.exec("tenant", `INSERT INTO outbox_events (id, tenant_id, event_type, subject, payload, occurred_at, published_at)
		VALUES (gen_random_uuid(), 'school-0001', 'billing.subscription.created.v1', 'skool.billing.subscription.created.v1', '{}', now(), now())`)
}

// v031Sources is the embedded migrations cut at a version: the files the v0.3.1 binary carries.
func v031Sources(t *testing.T, files embed.FS, upTo int) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		var v int
		if _, err := fmt.Sscanf(e.Name(), "%06d_", &v); err != nil || v > upTo {
			continue
		}
		data, err := fs.ReadFile(files, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = &fstest.MapFile{Data: data}
	}
	return out
}

// v031BootError is what v0.3.1's binaries would meet at boot on the old databases: their migration
// step (the files up to v0.3.1) must find nothing to do and no unknown version.
func (r *rehearsal) v031BootError() error {
	r.t.Helper()
	for name, src := range map[string]fs.FS{
		"member": v031Sources(r.t, member.MigrationFiles, memberV031),
		"tenant": v031Sources(r.t, tenant.MigrationFiles, tenantV031),
	} {
		d, err := iofs.New(src, ".")
		if err != nil {
			return err
		}
		m, err := migrate.NewWithSourceInstance("iofs", d, r.hostURL[name])
		if err != nil {
			return err
		}
		err = m.Up()
		_, _ = m.Close()
		if err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("%s-service: %w", name, err)
		}
	}
	return nil
}

// tenantEvents is a NATS server with tenant-service's TENANT_EVENTS stream holding the school
// events v0.3.1 published (the stream keeps 30 days), as billing-service meets it on its first start.
type tenantEvents struct {
	bus       *eventbus.NATSBus
	published int
	newer     int // settings events dated after their tenant row's updated_at, as tenant-service writes them
}

// publishSchoolEvents fills TENANT_EVENTS from the tenants: a registration for each school, and for
// every other school a registration under an older name followed by a settings change to the
// current name, dated a few ms after the row's updated_at (tenant-service sets updated_at first).
func (r *rehearsal) publishSchoolEvents() *tenantEvents {
	r.t.Helper()
	container, err := tcnats.Run(r.ctx, "nats:2.10-alpine", testcontainers.WithWaitStrategy(
		wait.ForListeningPort("4222/tcp").WithStartupTimeout(3*time.Minute)))
	if err != nil {
		testutil.DockerUnavailable(r.t, err)
	}
	r.t.Cleanup(func() { _ = container.Terminate(context.Background()) })
	natsURL, err := container.ConnectionString(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	bus, err := eventbus.NewNATSBus(natsURL)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(bus.Close)
	if err := bus.EnsureStream(r.ctx, "TENANT_EVENTS", []string{"skool.tenant.>"}); err != nil {
		r.t.Fatal(err)
	}
	events := &tenantEvents{bus: bus}
	publish := func(eventType string, id string, name string, subdomain string, at time.Time) {
		evt, err := eventbus.NewEvent(eventType, id, "tenant-service", map[string]string{"tenant_id": id, "name": name, "subdomain": subdomain})
		if err != nil {
			r.t.Fatal(err)
		}
		evt.OccurredAt = at
		if err := bus.Publish(r.ctx, evt); err != nil {
			r.t.Fatal(err)
		}
		events.published++
	}
	rows, err := r.pool("tenant").Query(r.ctx, `SELECT id, name, subdomain, created_at, COALESCE(updated_at, created_at) FROM tenants ORDER BY id`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var id, name, subdomain string
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &name, &subdomain, &createdAt, &updatedAt); err != nil {
			r.t.Fatal(err)
		}
		if i%2 == 0 {
			publish(billingDomain.EventTenantSchoolRegistered, id, "Before rename "+id, subdomain, createdAt)
			publish(billingDomain.EventTenantSchoolSettings, id, name, subdomain, updatedAt.Add(3*time.Millisecond))
			events.newer++
		} else {
			publish(billingDomain.EventTenantSchoolRegistered, id, name, subdomain, createdAt)
		}
		i++
	}
	if err := rows.Err(); err != nil {
		r.t.Fatal(err)
	}
	return events
}

// replaySchoolEvents runs billing-service's schools consumer (its handler and repository, on the
// rehearsal's billing database) under a new durable, as on billing-service's first start, until it
// has stored or skipped every retained event.
func (r *rehearsal) replaySchoolEvents(events *tenantEvents, durable string) time.Duration {
	r.t.Helper()
	repo, err := billingInfra.NewPostgresBillingRepository(r.pool("billing"))
	if err != nil {
		r.t.Fatal(err)
	}
	directory := billingService.NewSchoolDirectory(repo)
	var handled atomic.Int64
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	started := time.Now()
	err = events.bus.Subscribe(ctx, "TENANT_EVENTS", "skool.tenant.school.>", durable, func(ctx context.Context, evt eventbus.Event) error {
		if err := directory.HandleTenantEvent(ctx, evt); err != nil {
			return err
		}
		handled.Add(1)
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); handled.Load() < int64(events.published); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("billing's schools consumer handled %d of %d events", handled.Load(), events.published)
		}
	}
	return time.Since(started)
}

func TestSplitCopyRehearsal(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	r := newRehearsal(t)

	// v0.3.1: member and tenant at their v0.3.1 versions, with data.
	r.migrateTo("member", member.MigrationFiles, memberV031)
	r.migrateTo("tenant", tenant.MigrationFiles, tenantV031)
	r.seedV031()

	// Upgrade: this tree's migrations, as each service applies them on boot (window steps 3 and 5).
	r.migrateTo("member", member.MigrationFiles, 0)
	r.migrateTo("tenant", tenant.MigrationFiles, 0)
	r.migrateTo("payroll", payroll.MigrationFiles, 0)
	r.migrateTo("billing", billing.MigrationFiles, 0)
	before := r.snapshot()
	payslips := len(before["member.payslips"])
	t.Logf("rehearsal data: %d schools, %d staff, %d payroll runs, %d payslips, %d invoices, %d line items, %d payments",
		len(before["tenant.tenants->schools"]), rehearsalSchools*rehearsalStaffPerSchool, len(before["member.payroll_runs"]),
		payslips, len(before["tenant.platform_invoices"]), len(before["tenant.platform_invoice_line_items"]), len(before["tenant.platform_payments"]))

	t.Run("refuses while the outbox holds unpublished events", func(t *testing.T) {
		r.exec("member", `INSERT INTO outbox_events (id, tenant_id, event_type, subject, payload, occurred_at)
			VALUES ('00000000-0000-0000-0000-00000000d001', 'school-0001', 'payroll.run.approved.v1', 'skool.payroll.run.approved.v1', '{}', now())`)
		code, out, _ := r.run(nil, "--domain", "payroll")
		r.exec("member", `UPDATE outbox_events SET published_at = now() WHERE id = '00000000-0000-0000-0000-00000000d001'`)
		if code == 0 || !strings.Contains(out, "unpublished payroll events") {
			t.Fatalf("exit %d, want a refusal naming the outbox:\n%s", code, out)
		}
		if n := r.count("payroll", "SELECT count(*) FROM payslips"); n != 0 {
			t.Fatalf("payroll holds %d payslips after a refused run", n)
		}
	})

	t.Run("dry run writes nothing", func(t *testing.T) {
		out, took := r.mustRun("--dry-run")
		t.Logf("dry run: %s", took.Round(time.Millisecond))
		if !strings.Contains(out, fmt.Sprintf("would copy payslips (%d rows)", payslips)) {
			t.Fatalf("dry run output lacks the payslip count:\n%s", out)
		}
		if n := r.count("payroll", "SELECT count(*) FROM payslips") + r.count("billing", "SELECT count(*) FROM schools"); n != 0 {
			t.Fatalf("dry run wrote %d rows", n)
		}
	})

	t.Run("a malformed database URL fails without printing any part of it", func(t *testing.T) {
		cases := []struct {
			name string
			url  string
			want string
		}{
			{"raw slash in the password", "postgres://rehearsal:Sec/retTail@localhost:5432/rehearsal_member?sslmode=disable", "percent-encode"},
			{"raw question mark in the password", "postgres://rehearsal:Sec?ret=Tail@localhost:5432/rehearsal_member", "percent-encode"},
			{"port that is not a number", "postgres://rehearsal:pw@localhost:SecretPort/rehearsal_member", "port is not a number"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				code, out, _ := r.run([]string{"MEMBER_DATABASE_URL=" + tc.url}, "--verify-only", "--domain", "payroll")
				if code == 0 || !strings.Contains(out, tc.want) {
					t.Fatalf("exit %d, want a refusal saying %q:\n%s", code, tc.want, out)
				}
				for _, part := range []string{"Sec", "ret", "Tail", "rehearsal", "localhost", "Port"} {
					if strings.Contains(out, part) {
						t.Fatalf("output names %q, a part of the URL:\n%s", part, out)
					}
				}
			})
		}
	})

	// billing-service's first start (window step 4) creates its durable schools consumer, which
	// replays every school event TENANT_EVENTS still holds into billing.schools: before the copy
	// if it starts first, after it if not. Both orders must lose nothing and pass verify.
	events := r.publishSchoolEvents()

	t.Run("copy and verify move every row and leave the old tables untouched, with billing's schools consumer replaying before the copy", func(t *testing.T) {
		took := r.replaySchoolEvents(events, "billing-service-schools")
		t.Logf("schools consumer replay (%d events) before the copy: %s", events.published, took.Round(time.Millisecond))
		if n := r.count("billing", "SELECT count(*) FROM schools"); n != rehearsalSchools {
			t.Fatalf("billing.schools holds %d schools after the replay, want %d", n, rehearsalSchools)
		}
		out, took := r.mustRun()
		t.Logf("copy + verify (both domains): %s\n%s", took.Round(time.Millisecond), out)
		after := r.snapshot()
		if newer := assertMoved(t, after); newer != events.newer {
			t.Fatalf("%d schools keep a replayed newer event, want %d", newer, events.newer)
		}
		assertUntouched(t, before, after)
		for _, secret := range []string{"p@ss", "rehearsal_", "localhost:5432", "000-staff-", "ABA"} {
			if strings.Contains(out, secret) {
				t.Fatalf("output names %q; it must hold table names and numbers only", secret)
			}
		}
	})

	t.Run("billing's schools consumer replaying after the copy changes no school and verify passes", func(t *testing.T) {
		r.exec("billing", "TRUNCATE schools")
		r.mustRun("--force")
		if newer := assertMoved(t, r.snapshot()); newer != 0 {
			t.Fatalf("%d schools newer than their tenant row after a copy into an empty model", newer)
		}
		took := r.replaySchoolEvents(events, "billing-service-schools-after-copy")
		t.Logf("schools consumer replay (%d events) after the copy: %s", events.published, took.Round(time.Millisecond))
		out, took := r.mustRun("--verify-only")
		t.Logf("verify only after the replay: %s\n%s", took.Round(time.Millisecond), out)
		if newer := assertMoved(t, r.snapshot()); newer != events.newer {
			t.Fatalf("%d schools keep a replayed newer event, want %d", newer, events.newer)
		}
		if !strings.Contains(out, fmt.Sprintf("%d from newer events", events.newer)) {
			t.Fatalf("verify does not report the %d newer schools:\n%s", events.newer, out)
		}
	})

	t.Run("refuses a target that holds data unless forced, and a forced rerun gives the same data", func(t *testing.T) {
		code, out, _ := r.run(nil)
		if code == 0 || !strings.Contains(out, "--force") {
			t.Fatalf("exit %d, want a refusal pointing at --force:\n%s", code, out)
		}
		_, took := r.mustRun("--force")
		t.Logf("forced rerun (copy + verify): %s", took.Round(time.Millisecond))
		assertMoved(t, r.snapshot())
	})

	t.Run("verify fails on a lost row, a changed amount and an orphan", func(t *testing.T) {
		cases := []struct {
			name   string
			db     string
			damage string
			want   string
		}{
			{"one payslip dropped", "payroll", "DELETE FROM payslips WHERE id = (SELECT min(id) FROM payslips)", "payroll.payslips: rows"},
			{"one amount changed", "billing", "UPDATE platform_payments SET amount = amount + 0.01 WHERE id = (SELECT min(id) FROM platform_payments)", "billing.platform_payments: row hash differs"},
			{"one school renamed", "billing", "UPDATE schools SET name = name || ' ' WHERE tenant_id = 'school-0004'", "billing.schools: 1 rows differ"},
			{"one school older than its tenant row", "billing", "UPDATE schools SET source_event_at = source_event_at - interval '1 microsecond' WHERE tenant_id = 'school-0002'", "billing.schools: 1 rows older"},
			{"staff gone from member", "member", "UPDATE staff_members SET school_id = 'school-elsewhere' WHERE id = 'staff-4-4'", "orphans payroll staff"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r.exec(tc.db, tc.damage)
				code, out, took := r.run(nil, "--verify-only")
				if code == 0 || !strings.Contains(out, "MISMATCH") || !strings.Contains(out, tc.want) {
					t.Fatalf("exit %d, want a mismatch on %q:\n%s", code, tc.want, out)
				}
				t.Logf("verify only (failing): %s", took.Round(time.Millisecond))
				if tc.db == "member" {
					r.exec("member", "UPDATE staff_members SET school_id = 'school-0004' WHERE id = 'staff-4-4'")
				}
				r.mustRun("--force")
			})
		}
		_, took := r.mustRun("--verify-only")
		t.Logf("verify only (passing): %s", took.Round(time.Millisecond))
	})

	t.Run("rollback before reopen: v0.3.1 boots on the untouched old tables", func(t *testing.T) {
		assertUntouched(t, before, r.snapshot())
		// Every member and tenant migration newer than v0.3.1 (I4-B2 adds one to tenant) plus a
		// rehearsal one, so the downgrade always has something to undo.
		latest := r.copyLaterDownFiles("tenant", tenant.MigrationFiles, tenantV031)
		r.copyLaterDownFiles("member", member.MigrationFiles, memberV031)
		later := fmt.Sprintf("/rehearsal/migrations/tenant/%06d_rehearsal_later_change.down.sql", latest+1)
		if err := r.container.CopyToContainer(r.ctx, []byte("ALTER TABLE tenants DROP COLUMN rehearsal_later_column;\n"), later, 0o644); err != nil {
			t.Fatal(err)
		}
		r.exec("tenant", "ALTER TABLE tenants ADD COLUMN rehearsal_later_column TIMESTAMPTZ")
		r.exec("tenant", "UPDATE schema_migrations SET version = $1", latest+1)
		if err := r.v031BootError(); err == nil {
			t.Fatal("v0.3.1 tenant-service would boot on a newer schema; the rehearsal no longer proves the downgrade")
		}

		env := []string{"SPLIT_COPY_MIGRATIONS_DIR=/rehearsal/migrations"}
		if code, out, _ := r.run(env, "--downgrade", "--dry-run"); code != 0 || !strings.Contains(out, "would run") {
			t.Fatalf("dry-run downgrade: exit %d\n%s", code, out)
		}
		code, out, took := r.run(env, "--downgrade")
		if code != 0 {
			t.Fatalf("downgrade: exit %d\n%s", code, out)
		}
		t.Logf("downgrade: %s\n%s", took.Round(time.Millisecond), out)
		if n := r.count("tenant", "SELECT version FROM schema_migrations"); n != tenantV031 {
			t.Fatalf("tenant at version %d after the downgrade, want %d", n, tenantV031)
		}
		if n := r.count("member", "SELECT version FROM schema_migrations"); n != memberV031 {
			t.Fatalf("member at version %d after the downgrade, want %d", n, memberV031)
		}
		if err := r.v031BootError(); err != nil {
			t.Fatalf("v0.3.1 would not boot after the downgrade: %v", err)
		}
		assertUntouched(t, before, r.snapshot())
	})

	t.Run("rollback after reopen: the reverse copy brings writes since the reopen back", func(t *testing.T) {
		// Roll forward again, reopen, and write through the new services' databases.
		r.migrateTo("member", member.MigrationFiles, 0)
		r.migrateTo("tenant", tenant.MigrationFiles, 0)
		r.exec("billing", `INSERT INTO coupons (id, code, type, value) VALUES ('coupon-after-reopen', 'REOPEN5', 'PERCENTAGE', 5)`)
		r.exec("billing", `INSERT INTO platform_payments (id, invoice_id, tenant_id, amount, mode, status)
			SELECT 'pay-after-reopen', id, tenant_id, amount_due, 'CASH', 'COMPLETED' FROM platform_invoices WHERE status = 'OPEN' ORDER BY id LIMIT 1`)
		r.exec("payroll", `UPDATE payroll_runs SET status = 'APPROVED', approved_at = now() WHERE status = 'DRAFT'`)
		r.exec("payroll", `DELETE FROM salary_structures WHERE id = 'sal-staff-1-1'`)

		code, out, _ := r.run(nil, "--reverse")
		if code == 0 || !strings.Contains(out, "--force") {
			t.Fatalf("reverse into the old tables without --force: exit %d\n%s", code, out)
		}
		out, took := r.mustRun("--reverse", "--force")
		t.Logf("reverse copy + verify (both domains): %s\n%s", took.Round(time.Millisecond), out)
		after := r.snapshot()
		for _, table := range payrollTables {
			sameRows(t, "member."+table, after["payroll."+table], after["member."+table])
		}
		for _, table := range billingTables {
			sameRows(t, "tenant."+table, after["billing."+table], after["tenant."+table])
		}
		if n := r.count("tenant", "SELECT count(*) FROM platform_payments WHERE id = 'pay-after-reopen'"); n != 1 {
			t.Fatal("the payment made after the reopen is not back in tenant's database")
		}
		if n := r.count("member", "SELECT count(*) FROM payroll_runs WHERE status = 'DRAFT'"); n != 0 {
			t.Fatal("the approvals made after the reopen are not back in member's database")
		}
		r.mustRun("--downgrade")
		if err := r.v031BootError(); err != nil {
			t.Fatalf("v0.3.1 would not boot after the reverse copy: %v", err)
		}
	})
}

// copyLaterDownFiles puts the down files of every migration newer than keep into the container's
// migrations folder, as the runbook mounts this tree's migrations, and returns the newest version.
func (r *rehearsal) copyLaterDownFiles(name string, files embed.FS, keep int) int {
	r.t.Helper()
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		r.t.Fatal(err)
	}
	latest := 0
	for _, e := range entries {
		var v int
		if _, err := fmt.Sscanf(e.Name(), "%06d_", &v); err != nil {
			continue
		}
		latest = max(latest, v)
		if v <= keep || !strings.HasSuffix(e.Name(), ".down.sql") {
			continue
		}
		data, err := fs.ReadFile(files, e.Name())
		if err != nil {
			r.t.Fatal(err)
		}
		if err := r.container.CopyToContainer(r.ctx, data, "/rehearsal/migrations/"+name+"/"+e.Name(), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	return latest
}
