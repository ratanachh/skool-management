-- When a lock ends on its own. NULL means it lasts until a password reset, which keeps every account
-- locked before this column existed locked until then.
ALTER TABLE users ADD COLUMN locked_until TIMESTAMPTZ;
