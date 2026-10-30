package zitadel

import _ "embed"

//go:embed seeds/users.json
var SeedUsersJSON []byte

type SeedUserRecord struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Password  string `json:"password"`
	Role      string `json:"role"`
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
}

