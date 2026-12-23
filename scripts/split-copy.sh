#!/usr/bin/env bash
# split-copy.sh: the v0.4.0 data move (ADR-007 §2, row I4-D1).
#
# Forward (default): copies the payroll tables from member's database to payroll's, and the
# billing tables plus billing's schools read model (from tenants) from tenant's database to
# billing's. Reverse (--reverse): copies payroll and billing tables back into the old tables, for a
# rollback to v0.3.1 after the reopen. Every copy runs in one transaction per domain, after a
# TRUNCATE of the target tables, and keeps IDs and timestamps; sequences are set past the copied
# rows. Billing's schools model is merged instead (billing-service may already fill it from
# replayed tenant events; see copy_stream). Verify then compares, per table, row counts, an ordered
# hash of every row and the sum of every numeric column, and each school's name and subdomain, and
# checks that the moved rows still name staff, schools and tenants that exist in member's and
# tenant's databases. Any mismatch fails the run.
#
# Database URLs come from the environment only: MEMBER_DATABASE_URL, TENANT_DATABASE_URL,
# PAYROLL_DATABASE_URL, BILLING_DATABASE_URL (postgres://user:pass@host:port/db?sslmode=...), with
# reserved characters in the user and password percent-encoded (a raw / or ? is refused).
# They are never printed or passed on a command line; the output holds table names and numbers.
# The databases the data comes from are opened read-only (default_transaction_read_only).
#
# Needs bash, psql and pg_dump of the server's major version: run it in the postgres image (see
# docs/ops/runbook-v0.4.0-split.md).
#
# Usage: split-copy.sh [--dry-run] [--force] [--reverse] [--verify-only] [--domain payroll|billing|all]
#        split-copy.sh --downgrade [--dry-run]   (rollback: schema back to v0.3.1's versions)
set -euo pipefail
umask 077

PAYROLL_TABLES=(salary_structures payroll_runs payslips)
BILLING_TABLES=(subscription_plans coupons tenant_subscriptions platform_invoices platform_invoice_line_items platform_payments)
# The last migration version of each old database at v0.3.1; --downgrade brings them back to it.
V031_MEMBER_VERSION=10
V031_TENANT_VERSION=13
MIGRATIONS_DIR=${SPLIT_COPY_MIGRATIONS_DIR:-"$(cd "$(dirname "$0")/.." && pwd)/migrations"}

dry_run=false force=false reverse=false verify_only=false downgrade=false domain=all

die() {
	echo "split-copy: FAILED: $*" >&2
	exit 1
}
log() { echo "split-copy: $*"; }

usage() {
	sed -n '/^# Usage:/,/^set /p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'
	exit 2
}

while [[ $# -gt 0 ]]; do
	case $1 in
	--dry-run) dry_run=true ;;
	--force) force=true ;;
	--reverse) reverse=true ;;
	--verify-only) verify_only=true ;;
	--downgrade) downgrade=true ;;
	--domain)
		[[ $# -ge 2 ]] || usage
		domain=$2
		shift
		;;
	-h | --help) usage ;;
	*) usage ;;
	esac
	shift
done
case $domain in payroll | billing | all) ;; *) usage ;; esac

# ---------------------------------------------------------------------------------------------
# Connections. A URL is split into libpq's PG* variables inside a subshell, so it never reaches a
# command line (ps) or the output.

urldecode() {
	local s=${1//\\/\\\\}
	printf '%b' "${s//%/\\x}"
}

# use_url exports the PG* variables for a postgres:// URL in the current (sub)shell.
use_url() {
	local url=$1 rest auth hostport query="" path="" pair key value
	case $url in postgres://* | postgresql://*) ;; *) die "a database URL must start with postgres://" ;; esac
	rest=${url#*://}
	# The authority (user:password@host:port) ends at the first / or ?. A raw / or ? in the password
	# would end it early and push part of the password into the host, port or query, which a later
	# error could print: refuse that with a message that quotes no part of the URL.
	local authority=${rest%%[/?]*}
	rest=${rest:${#authority}}
	[[ $rest != *@* ]] || die "a database URL's user or password holds a raw '/' or '?': percent-encode it (%2F, %3F)"
	if [[ $rest == *\?* ]]; then
		query=${rest#*\?}
		rest=${rest%%\?*}
	fi
	[[ $rest != /* ]] || path=${rest#/}
	auth=""
	hostport=$authority
	if [[ $authority == *@* ]]; then
		auth=${authority%@*}
		hostport=${authority##*@}
	fi
	[[ $hostport != \[* ]] || die "IPv6 hosts in database URLs are not supported; use a name"
	unset PGSERVICE PGSERVICEFILE PGPASSFILE PGSSLMODE PGSSLROOTCERT PGSSLCERT PGSSLKEY PGCONNECT_TIMEOUT
	export PGHOST=${hostport%%:*} PGPORT=5432
	[[ $hostport != *:* ]] || PGPORT=${hostport##*:}
	[[ -n $PGHOST ]] || die "a database URL names no host"
	[[ $PGPORT =~ ^[0-9]{1,5}$ ]] || die "a database URL's port is not a number"
	PGUSER=$(urldecode "${auth%%:*}")
	PGPASSWORD=""
	[[ $auth != *:* ]] || PGPASSWORD=$(urldecode "${auth#*:}")
	PGDATABASE=$(urldecode "$path")
	export PGUSER PGPASSWORD PGDATABASE
	[[ -n $PGPASSWORD ]] || unset PGPASSWORD
	if [[ -n $query ]]; then
		local IFS='&'
		for pair in $query; do
			key=${pair%%=*}
			value=$(urldecode "${pair#*=}")
			case $key in
			sslmode) export PGSSLMODE=$value ;;
			sslrootcert) export PGSSLROOTCERT=$value ;;
			sslcert) export PGSSLCERT=$value ;;
			sslkey) export PGSSLKEY=$value ;;
			connect_timeout) export PGCONNECT_TIMEOUT=$value ;;
			application_name) ;;
			*) die "unsupported database URL parameter: $key" ;;
			esac
		done
	fi
}

# on DB MODE COMMAND...: runs COMMAND against DB (member, tenant, payroll, billing). MODE ro opens
# every transaction read-only, so nothing run through it can write.
on() {
	local db=$1 mode=$2 var
	shift 2
	var="$(printf '%s' "$db" | tr '[:lower:]' '[:upper:]')_DATABASE_URL"
	[[ -n ${!var:-} ]] || die "$var is not set"
	(
		use_url "${!var}"
		export PGTZ=UTC PGAPPNAME=split-copy PGCLIENTENCODING=UTF8 PGDATESTYLE=ISO
		if [[ $mode == ro ]]; then
			export PGOPTIONS="-c default_transaction_read_only=on"
		else
			unset PGOPTIONS
		fi
		"$@"
	)
}

# PSQL: no psqlrc, stop on the first error, terse errors (no DETAIL or CONTEXT, which can quote a
# row's values).
PSQL=(psql -X -q -v ON_ERROR_STOP=1 -v VERBOSITY=terse -v SHOW_CONTEXT=never)

# q DB MODE SQL: one value per line, unaligned.
q() { on "$1" "$2" "${PSQL[@]}" -A -t -c "$3"; }

# ---------------------------------------------------------------------------------------------
# Plan.

tables_of() {
	case $1 in
	payroll) echo "${PAYROLL_TABLES[@]}" ;;
	billing) echo "${BILLING_TABLES[@]}" ;;
	esac
}
old_db_of() { [[ $1 == payroll ]] && echo member || echo tenant; }
src_of() { if $reverse; then echo "$1"; else old_db_of "$1"; fi; }
dst_of() { if $reverse; then old_db_of "$1"; else echo "$1"; fi; }
domains() { if [[ $domain == all ]]; then echo payroll billing; else echo "$domain"; fi; }

sql_list() { # sql_list a b c -> 'a','b','c'
	local out="" t
	for t in "$@"; do out+="${out:+,}'$t'"; done
	echo "$out"
}

# ---------------------------------------------------------------------------------------------
# Checks before a copy.

# check_columns DOMAIN: every table has the same columns and types in source and target.
check_columns() {
	local d=$1 t a b
	for t in $(tables_of "$d"); do
		local sql="SELECT string_agg(attname || ' ' || format_type(atttypid, atttypmod), ', ' ORDER BY attname)
			FROM pg_attribute WHERE attrelid = to_regclass('public.$t') AND attnum > 0 AND NOT attisdropped"
		a=$(q "$(src_of "$d")" ro "$sql")
		b=$(q "$(dst_of "$d")" ro "$sql")
		[[ -n $a ]] || die "$t: missing in $(src_of "$d")'s database"
		[[ -n $b ]] || die "$t: missing in $(dst_of "$d")'s database (migrations not applied?)"
		[[ $a == "$b" ]] || die "$t: columns differ between $(src_of "$d") and $(dst_of "$d")"
	done
}

# check_outbox DOMAIN: no unpublished domain event is left in the source outbox (ADR-007 §2).
check_outbox() {
	local d=$1 n
	n=$(q "$(src_of "$d")" ro "SELECT count(*) FROM public.outbox_events WHERE published_at IS NULL AND event_type LIKE '$d.%'")
	[[ $n == 0 ]] || die "$(src_of "$d") outbox holds $n unpublished $d events; wait for the outbox to drain"
	log "$d: source outbox drained"
}

# target_rows DOMAIN: rows the copy would replace. Billing's seeded plans do not count (the copy
# replaces them by design), nor does billing's schools read model: billing-service's consumer fills
# it from tenant-service's retained events as soon as it first starts, and the copy merges into it
# (copy_stream). In the new databases the outbox does count.
target_rows() {
	local d=$1 tabs=() t sql=""
	for t in $(tables_of "$d"); do
		[[ $t == subscription_plans && $reverse == false ]] || tabs+=("$t")
	done
	$reverse || tabs+=(outbox_events)
	for t in "${tabs[@]}"; do sql+="${sql:+ + }(SELECT count(*) FROM public.$t)"; done
	q "$(dst_of "$d")" ro "SELECT $sql"
}

# ---------------------------------------------------------------------------------------------
# Copy.

# setval_sql TABLE...: moves every sequence owned by a column of the tables past the copied rows.
setval_sql() {
	cat <<SQL
DO \$setval\$
DECLARE r record; m bigint;
BEGIN
	FOR r IN
		SELECT s.oid::regclass AS seq, t.relname AS tbl, a.attname AS col
		FROM pg_catalog.pg_depend d
		JOIN pg_catalog.pg_class s ON s.oid = d.objid AND s.relkind = 'S'
		JOIN pg_catalog.pg_class t ON t.oid = d.refobjid
		JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND a.attnum = d.refobjsubid
		WHERE d.deptype IN ('a', 'i') AND t.relnamespace = 'public'::regnamespace
		  AND t.relname IN ($(sql_list "$@"))
	LOOP
		EXECUTE format('SELECT max(%I) FROM public.%I', r.col, r.tbl) INTO m;
		PERFORM pg_catalog.setval(r.seq, coalesce(m, 1), m IS NOT NULL);
	END LOOP;
END
\$setval\$;
SQL
}

SCHOOLS_SOURCE="SELECT id, name, subdomain, COALESCE(updated_at, created_at, 'epoch'::timestamptz) FROM public.tenants"

# copy_stream DOMAIN: the SQL the target runs, in one transaction.
copy_stream() {
	local d=$1 t tabs=() dump=() src
	src=$(src_of "$d")
	read -r -a tabs <<<"$(tables_of "$d")"
	for t in "${tabs[@]}"; do dump+=(-t "public.$t"); done
	echo "BEGIN;"
	echo "SET LOCAL lock_timeout = '30s';"
	echo "TRUNCATE $(echo "${tabs[*]}" | sed 's/[a-z_]\{1,\}/public.&/g; s/ /, /g');"
	on "$src" ro pg_dump --data-only --no-owner --no-privileges --no-sync "${dump[@]}" || exit 1
	if [[ $d == billing && $reverse == false ]]; then
		# billing-service's consumer may already have stored schools from replayed tenant events, and
		# may store more during or after the copy. Merge as the consumer does (billing's
		# SaveSchool): a row from a newer event wins, so neither order loses or ages a school; a row
		# as old as the tenant row is rewritten from it. Rows of tenants the source no longer holds
		# go, as a TRUNCATE would have dropped them.
		echo "CREATE TEMP TABLE split_schools (LIKE public.schools) ON COMMIT DROP;"
		echo "COPY split_schools (tenant_id, name, subdomain, source_event_at) FROM stdin;"
		on "$src" ro "${PSQL[@]}" -c "COPY ($SCHOOLS_SOURCE ORDER BY id) TO STDOUT" || exit 1
		echo '\.'
		cat <<'SQL'
DELETE FROM public.schools s WHERE NOT EXISTS (SELECT 1 FROM split_schools x WHERE x.tenant_id = s.tenant_id);
INSERT INTO public.schools (tenant_id, name, subdomain, source_event_at)
SELECT tenant_id, name, subdomain, source_event_at FROM split_schools
ON CONFLICT (tenant_id) DO UPDATE
SET name = EXCLUDED.name, subdomain = EXCLUDED.subdomain, source_event_at = EXCLUDED.source_event_at
WHERE schools.source_event_at <= EXCLUDED.source_event_at;
SQL
	fi
	setval_sql "${tabs[@]}"
	echo "COMMIT;"
}

copy_domain() {
	local d=$1 started
	started=$(date +%s)
	set -o pipefail
	copy_stream "$d" | on "$(dst_of "$d")" rw "${PSQL[@]}" >/dev/null ||
		die "$d: copy into $(dst_of "$d") failed and was rolled back"
	log "$d: copied $(src_of "$d") -> $(dst_of "$d") in $(($(date +%s) - started))s"
}

# ---------------------------------------------------------------------------------------------
# Verify.

# fingerprint DB TABLE: rows | ordered md5 of every row as JSON (column order does not matter) |
# the sum of every numeric column.
fingerprint() {
	local db=$1 t=$2 sums
	sums=$(q "$db" ro "SELECT coalesce(string_agg(format('coalesce(sum(t.%I), 0)::text', attname), ' || '','' || ' ORDER BY attname), '''''')
		FROM pg_attribute WHERE attrelid = 'public.$t'::regclass AND attnum > 0 AND NOT attisdropped
		AND atttypid = 'numeric'::regtype")
	q "$db" ro "SELECT count(*) || '|' || coalesce(md5(string_agg(to_jsonb(t)::text, E'\n' ORDER BY t.id COLLATE \"C\")), '-') || '|' || ($sums)
		FROM public.$t t"
}

failures=0
fail() {
	echo "split-copy: MISMATCH: $*" >&2
	failures=$((failures + 1))
}

compare() { # compare DOMAIN LABEL SRC_FP DST_FP
	local d=$1 label=$2 a=$3 b=$4
	local ra=${a%%|*} rb=${b%%|*}
	if [[ $a == "$b" ]]; then
		log "verify $d.$label: rows $ra = $rb, hash and sums equal"
		return
	fi
	[[ $ra == "$rb" ]] || fail "$d.$label: rows $ra in $(src_of "$d"), $rb in $(dst_of "$d")"
	[[ $(cut -d'|' -f2 <<<"$a") == $(cut -d'|' -f2 <<<"$b") ]] || fail "$d.$label: row hash differs"
	[[ $(cut -d'|' -f3- <<<"$a") == $(cut -d'|' -f3- <<<"$b") ]] || fail "$d.$label: numeric sums differ"
}

# orphans CHECKER_DB DATA_DB COLLECT_SQL MISSING_SQL LABEL: rows of DATA_DB (COLLECT_SQL, one JSON
# array of keys) that CHECKER_DB does not know (MISSING_SQL counts them from the json in :keys).
orphans() {
	local checker=$1 data=$2 collect=$3 missing=$4 label=$5 keys n tag='$split_keys$'
	keys=$(q "$data" ro "$collect")
	[[ $keys != *"$tag"* ]] || die "$label: an ID holds the quoting tag; cannot check"
	n=$(on "$checker" ro "${PSQL[@]}" -A -t <<<"SELECT count(*) FROM json_array_elements(${tag}${keys}${tag}::json) AS k(v) WHERE ${missing};")
	if [[ $n == 0 ]]; then
		log "orphans $label: none"
	else
		fail "orphans $label: $n"
	fi
}

# check_schools: billing's schools model against tenants. billing-service's consumer may have
# stored a replayed event newer than the tenant row (its time is a few ms past updated_at), so a
# school passes when its name and subdomain equal the tenant's and its source_event_at is not older.
# Schools of tenants the source no longer holds can only come from a replay after the copy; they
# are reported, not failed (no moved row names them: the orphan check covers those).
check_schools() {
	local tag='$split_keys$' keys res n missing differ older newer extra
	keys=$(q tenant ro "SELECT coalesce(json_agg(jsonb_build_array(s.id, s.name, s.subdomain, s.at) ORDER BY s.id), '[]')
		FROM ($SCHOOLS_SOURCE) AS s(id, name, subdomain, at)")
	[[ $keys != *"$tag"* ]] || die "billing.schools: a school holds the quoting tag; cannot check"
	res=$(on billing ro "${PSQL[@]}" -A -t <<<"WITH k AS (
			SELECT v->>0 AS id, v->>1 AS name, v->>2 AS subdomain, (v->>3)::timestamptz AS at
			FROM json_array_elements(${tag}${keys}${tag}::json) AS j(v))
		SELECT count(*) || '|' || count(*) FILTER (WHERE b.tenant_id IS NULL)
			|| '|' || count(*) FILTER (WHERE b.tenant_id IS NOT NULL AND (b.name <> k.name OR b.subdomain <> k.subdomain))
			|| '|' || count(*) FILTER (WHERE b.source_event_at < k.at)
			|| '|' || count(*) FILTER (WHERE b.source_event_at > k.at)
			|| '|' || (SELECT count(*) FROM public.schools x WHERE NOT EXISTS (SELECT 1 FROM k WHERE k.id = x.tenant_id))
		FROM k LEFT JOIN public.schools b ON b.tenant_id = k.id;")
	IFS='|' read -r n missing differ older newer extra <<<"$res"
	((missing == 0)) || fail "billing.schools: $missing of $n schools missing"
	((differ == 0)) || fail "billing.schools: $differ rows differ in name or subdomain"
	((older == 0)) || fail "billing.schools: $older rows older than the tenant row (source_event_at)"
	((extra == 0)) || log "verify billing.schools: $extra rows of tenants no longer in tenant's database (replayed events), kept"
	if ((missing + differ + older == 0)); then
		log "verify billing.schools: rows $n = $n, names and subdomains equal, $newer from newer events"
	fi
}

check_orphans() {
	local d=$1 data=$2
	if [[ $d == payroll ]]; then
		orphans member "$data" \
			"SELECT coalesce(json_agg(DISTINCT jsonb_build_array(school_id, staff_id)), '[]') FROM (SELECT school_id, staff_id FROM public.salary_structures UNION SELECT school_id, staff_id FROM public.payslips) x" \
			"NOT EXISTS (SELECT 1 FROM public.staff_members m WHERE m.school_id = k.v->>0 AND m.id = k.v->>1)" \
			"payroll staff -> member.staff_members"
		if [[ -n ${TENANT_DATABASE_URL:-} ]]; then
			orphans tenant "$data" \
				"SELECT coalesce(json_agg(DISTINCT school_id), '[]') FROM (SELECT school_id FROM public.salary_structures UNION SELECT school_id FROM public.payroll_runs UNION SELECT school_id FROM public.payslips) x" \
				"NOT EXISTS (SELECT 1 FROM public.tenants t WHERE t.id = k.v #>> '{}')" \
				"payroll schools -> tenant.tenants"
		fi
	else
		orphans tenant "$data" \
			"SELECT coalesce(json_agg(DISTINCT tenant_id), '[]') FROM (SELECT tenant_id FROM public.tenant_subscriptions UNION SELECT tenant_id FROM public.platform_invoices UNION SELECT tenant_id FROM public.platform_payments) x" \
			"NOT EXISTS (SELECT 1 FROM public.tenants t WHERE t.id = k.v #>> '{}')" \
			"billing tenants -> tenant.tenants"
	fi
}

verify_domain() {
	local d=$1 t started
	started=$(date +%s)
	for t in $(tables_of "$d"); do
		compare "$d" "$t" "$(fingerprint "$(src_of "$d")" "$t")" "$(fingerprint "$(dst_of "$d")" "$t")"
	done
	if [[ $d == billing && $reverse == false ]]; then
		check_schools
	fi
	check_orphans "$d" "$(dst_of "$d")"
	log "$d: verified in $(($(date +%s) - started))s"
}

# ---------------------------------------------------------------------------------------------
# Downgrade (rollback): bring member's and tenant's schema back to v0.3.1's versions by running
# the down files of every later migration, so v0.3.1's binaries find a version they know.

downgrade_db() {
	local db=$1 keep=$2 current dirty v file
	IFS='|' read -r current dirty <<<"$(q "$db" ro "SELECT version, dirty FROM public.schema_migrations")"
	[[ $dirty == f ]] || die "$db: schema_migrations is dirty at version $current; fix it by hand first"
	if ((current <= keep)); then
		log "downgrade $db: at version $current, nothing to do (v0.3.1 = $keep)"
		return
	fi
	for ((v = current; v > keep; v--)); do
		file=$(ls "$MIGRATIONS_DIR/$db/"$(printf '%06d' "$v")_*.down.sql 2>/dev/null | head -n 1 || true)
		[[ -n $file ]] || die "$db: no down file for version $v in $MIGRATIONS_DIR/$db"
		if $dry_run; then
			log "downgrade $db: would run $(basename "$file")"
			continue
		fi
		{
			echo "BEGIN;"
			cat "$file"
			echo ";"
			echo "UPDATE public.schema_migrations SET version = $((v - 1)), dirty = false;"
			echo "COMMIT;"
		} | on "$db" rw "${PSQL[@]}" >/dev/null || die "$db: $(basename "$file") failed and was rolled back"
		log "downgrade $db: ran $(basename "$file")"
	done
}

# ---------------------------------------------------------------------------------------------

for tool in psql pg_dump; do command -v "$tool" >/dev/null || die "$tool not found; run this in the postgres image"; done

if $downgrade; then
	downgrade_db tenant "$V031_TENANT_VERSION"
	downgrade_db member "$V031_MEMBER_VERSION"
	log "downgrade done"
	exit 0
fi

run_started=$(date +%s)
direction=forward
! $reverse || direction=reverse
log "direction $direction, domains: $(domains)$($dry_run && echo ', dry run')"

for d in $(domains); do
	check_columns "$d"
	if ! $verify_only; then
		check_outbox "$d"
		rows=$(target_rows "$d")
		if [[ $rows != 0 ]] && ! $force; then
			die "$d: $(dst_of "$d")'s database already holds $rows rows; rerun with --force to replace them, or --verify-only"
		fi
		log "$d: target holds $rows rows$([[ $rows == 0 ]] || echo ', replaced (--force)')"
	fi
	if $dry_run; then
		for t in $(tables_of "$d"); do
			log "$d: would copy $t ($(q "$(src_of "$d")" ro "SELECT count(*) FROM public.$t") rows)"
		done
		check_orphans "$d" "$(src_of "$d")"
		continue
	fi
	$verify_only || copy_domain "$d"
	verify_domain "$d"
done

((failures == 0)) || die "$failures check(s) failed; do not reopen (runbook: rollback)"
log "done in $(($(date +%s) - run_started))s$($dry_run && echo ' (dry run, nothing written)')"
