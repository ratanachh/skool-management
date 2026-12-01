#!/bin/sh
# Prepares the storage: both buckets closed to anonymous callers, and a key for the gateway that can
# only use these buckets. Stops at the first step that fails. Safe to run again on an existing volume.
set -eu

mc alias set myminio http://minio:9000 "$MINIO_ROOT_USER" "$MINIO_ROOT_PASSWORD"

mc mb --ignore-existing myminio/skool-public
mc mb --ignore-existing myminio/skool-private

# The policy is kept with the bucket, so an older volume is closed only by setting it to none.
mc anonymous set none myminio/skool-public
mc anonymous set none myminio/skool-private

mc admin policy create myminio skool-gateway /gateway-policy.json
mc admin user add myminio "$MINIO_ACCESS_KEY" "$MINIO_SECRET_KEY"
mc admin policy attach myminio skool-gateway --user "$MINIO_ACCESS_KEY"
