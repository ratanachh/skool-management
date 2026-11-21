// Command service-keygen prints a new service-token key pair for every service that calls another
// service's /internal routes, as environment variables: each SERVICE_TOKEN_KEY_<SERVICE> goes to
// that service only, and SERVICE_TOKEN_PUBLIC_KEYS to the services that receive internal calls
// (it is public, so it can go to every service). See pkg/servicetoken.
package main

import (
	"crypto/ed25519"
	"fmt"
	"log"

	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

func main() {
	public := make(map[string]ed25519.PublicKey)
	for _, service := range servicetoken.Callers() {
		privateKey, publicKey, err := servicetoken.GenerateKeyPair()
		if err != nil {
			log.Fatalf("service-keygen: %v", err)
		}
		key, err := servicetoken.ParsePublicKey(publicKey)
		if err != nil {
			log.Fatalf("service-keygen: %v", err)
		}
		public[service] = key
		fmt.Printf("# %s only:\n%s=%s\n", service, servicetoken.PrivateKeyEnv(service), privateKey)
	}
	fmt.Println("# every service that serves /internal routes (public):")
	fmt.Printf("SERVICE_TOKEN_PUBLIC_KEYS=%s\n", servicetoken.FormatPublicKeys(public))
}
