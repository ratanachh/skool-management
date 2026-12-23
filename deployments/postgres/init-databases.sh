#!/bin/bash
set -e

echo "==> Initializing Isolated Databases for Skool Microservices in PostgreSQL..."

function create_db_if_not_exists() {
    local db_name=$1
    echo "Checking database: $db_name"
    psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
        SELECT 'CREATE DATABASE $db_name'
        WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '$db_name')\gexec
EOSQL
}

create_db_if_not_exists "skool_auth"
create_db_if_not_exists "skool_tenant"
create_db_if_not_exists "skool_academic"
create_db_if_not_exists "skool_member"
create_db_if_not_exists "skool_assessment"
create_db_if_not_exists "skool_notification"
create_db_if_not_exists "skool_finance"
create_db_if_not_exists "skool_billing"
create_db_if_not_exists "skool_payroll"
create_db_if_not_exists "zt_skool_saas"

echo "==> All microservice databases initialized successfully!"
