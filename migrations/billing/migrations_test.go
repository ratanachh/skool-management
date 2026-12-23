package billing_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	billingMigrations "github.com/ratanachh/skool-management/migrations/billing"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

// billingTables are the tables billing-service takes over from tenant-service (ADR-007 §2).
var billingTables = []string{"subscription_plans", "coupons", "tenant_subscriptions", "platform_invoices", "platform_invoice_line_items", "platform_payments", "outbox_events"}

// describeTables lists each table's columns (name, type, null, default) and its indexes and
// constraints, in a stable order, so two databases can be compared.
func describeTables(t *testing.T, pool *pgxpool.Pool) map[string][]string {
	t.Helper()
	ctx := context.Background()
	out := map[string][]string{}
	rows, err := pool.Query(ctx, `
		SELECT table_name, column_name, data_type, COALESCE(character_maximum_length, 0), COALESCE(numeric_precision, 0),
		       COALESCE(numeric_scale, 0), is_nullable, COALESCE(column_default, '')
		FROM information_schema.columns WHERE table_schema = 'public' AND table_name = ANY($1)
		ORDER BY table_name, column_name`, billingTables)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var table, column, dataType, nullable, def string
		var length, precision, scale int
		if err := rows.Scan(&table, &column, &dataType, &length, &precision, &scale, &nullable, &def); err != nil {
			t.Fatal(err)
		}
		out[table] = append(out[table], fmt.Sprintf("column %s %s(%d,%d,%d) null=%s default=%s", column, dataType, length, precision, scale, nullable, def))
	}
	rows.Close()
	rows, err = pool.Query(ctx, `
		SELECT tablename, indexdef FROM pg_indexes WHERE schemaname = 'public' AND tablename = ANY($1)
		UNION ALL
		SELECT rel.relname, pg_get_constraintdef(con.oid) FROM pg_constraint con JOIN pg_class rel ON rel.oid = con.conrelid
		WHERE rel.relname = ANY($1)`, billingTables)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var table, def string
		if err := rows.Scan(&table, &def); err != nil {
			t.Fatal(err)
		}
		out[table] = append(out[table], def)
	}
	rows.Close()
	for table := range out {
		slices.Sort(out[table])
	}
	return out
}

// billing-service's database has tenant-service's billing tables in their final shape, column for
// column, index for index: the copy tool (I4-D1) moves rows between them unchanged. tenant's own
// outbox serves the tenant tables too, so only its columns are compared.
func TestMigrations_BillingTablesMatchTenantServicesFinalShape(t *testing.T) {
	billingPool, cleanup := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	tenantPool, cleanupTenant := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	t.Cleanup(cleanupTenant)

	billing, tenant := describeTables(t, billingPool), describeTables(t, tenantPool)
	for _, table := range billingTables {
		got, want := billing[table], tenant[table]
		if len(got) == 0 {
			t.Errorf("billing database has no table %s", table)
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s differs from tenant-service's:\nbilling: %s\ntenant:  %s", table, strings.Join(got, "\n         "), strings.Join(want, "\n         "))
		}
	}
	var foreign int
	if err := billingPool.QueryRow(context.Background(), `
		SELECT count(*) FROM pg_constraint con JOIN pg_class ref ON ref.oid = con.confrelid
		WHERE con.contype = 'f' AND NOT (ref.relname = ANY($1))`, billingTables).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	if foreign != 0 {
		t.Errorf("%d foreign keys point outside billing", foreign)
	}
}

// A fresh billing database has the platform's six plans with the limits tenant-service seeded, and
// running the seed again changes nothing (ON CONFLICT DO NOTHING keeps copied plans).
func TestMigrations_SeedThePlatformPlans(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	ctx := context.Background()

	want := map[string]string{
		"plan-starter-monthly":    "300/25/25600",
		"plan-growth-monthly":     "1000/80/102400",
		"plan-enterprise-monthly": "0/0/0",
		"plan-public-free":        "600/40/20480",
		"plan-public-pro":         "2500/150/102400",
		"plan-public-flex":        "0/0/204800",
	}
	check := func() {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT id, max_students, max_teachers, max_storage_mb FROM subscription_plans WHERE is_active`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var id string
			var students, teachers int
			var storage int64
			if err := rows.Scan(&id, &students, &teachers, &storage); err != nil {
				t.Fatal(err)
			}
			got[id] = fmt.Sprintf("%d/%d/%d", students, teachers, storage)
		}
		if len(got) != len(want) {
			t.Errorf("plans = %v, want %v", got, want)
		}
		for id, limits := range want {
			if got[id] != limits {
				t.Errorf("%s limits = %q, want %q", id, got[id], limits)
			}
		}
	}
	check()

	if _, err := pool.Exec(ctx, `UPDATE subscription_plans SET max_students = 301 WHERE id = 'plan-starter-monthly'`); err != nil {
		t.Fatal(err)
	}
	seed, err := billingMigrations.MigrationFiles.ReadFile("000002_seed_subscription_plans.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(seed)); err != nil {
		t.Fatal(err)
	}
	var students int
	if err := pool.QueryRow(ctx, `SELECT max_students FROM subscription_plans WHERE id = 'plan-starter-monthly'`).Scan(&students); err != nil || students != 301 {
		t.Errorf("after the seed ran again: max_students = %d (%v), want the copied 301 kept", students, err)
	}
}
