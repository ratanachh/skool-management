// Command identity-keygen prints a new gateway identity key pair (Ed25519) as environment
// variables: GATEWAY_IDENTITY_PRIVATE_KEY goes to api-gateway only, GATEWAY_IDENTITY_PUBLIC_KEY to
// every service. See pkg/servicetoken/identity.go.
package main

import (
	"fmt"
	"log"

	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

func main() {
	privateKey, publicKey, err := servicetoken.GenerateIdentityKeyPair()
	if err != nil {
		log.Fatalf("identity-keygen: %v", err)
	}
	fmt.Println("# api-gateway only:")
	fmt.Printf("GATEWAY_IDENTITY_PRIVATE_KEY=%s\n", privateKey)
	fmt.Println("# every service:")
	fmt.Printf("GATEWAY_IDENTITY_PUBLIC_KEY=%s\n", publicKey)
}
