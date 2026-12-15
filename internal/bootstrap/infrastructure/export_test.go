package infrastructure

// Unexported steps of Seeds.EnsureTenantDatabase, tested on their own.
var (
	EnsureSeedTenants = ensureSeedTenants
	EnsureDemoSMTP    = ensureDemoSMTP
)

// TransientIfUnreachable is how a database error is sorted into transient and final.
var TransientIfUnreachable = transientIfUnreachable
