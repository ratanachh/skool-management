// Package servicetokentest gives tests fixed keys: the gateway identity key pair, so they can mint
// identity assertions the way the API gateway does and verify them the way a service does, and a
// service-token key pair per service name.
//
// The key pair is public in this repository: never use it outside tests.
package servicetokentest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"

	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// seed is the test key pair's private seed (32 bytes, deliberately not random).
var seed = []byte("skool-test-gateway-identity-key!")

// PrivateKey is the test gateway's private key, encoded as GATEWAY_IDENTITY_PRIVATE_KEY expects.
var PrivateKey = base64.StdEncoding.EncodeToString(seed)

// PublicKey is the matching public key, encoded as GATEWAY_IDENTITY_PUBLIC_KEY expects.
var PublicKey = base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))

// Signer returns an identity signer holding the test gateway's private key.
func Signer() *servicetoken.IdentitySigner {
	return servicetoken.NewIdentitySigner(ed25519.NewKeyFromSeed(seed))
}

// Verifier returns an identity verifier for audience (e.g. "member-service") that trusts the test
// gateway's public key.
func Verifier(audience string) *servicetoken.IdentityVerifier {
	return servicetoken.NewIdentityVerifier(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey), audience)
}

// ForeignSigner returns an identity signer holding a different key, standing in for anyone who is
// not the gateway (for example a compromised service).
func ForeignSigner() *servicetoken.IdentitySigner {
	return servicetoken.NewIdentitySigner(ed25519.NewKeyFromSeed([]byte("not-the-gateway-identity-key-!!!")))
}

// serviceKey is service's fixed test service-token key, derived from its name.
func serviceKey(service string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("skool-test-service-token-key|" + service))
	return ed25519.NewKeyFromSeed(seed[:])
}

// ServiceKey is service's test private key, encoded as SERVICE_TOKEN_KEY_<SERVICE> expects.
func ServiceKey(service string) string {
	return base64.StdEncoding.EncodeToString(serviceKey(service).Seed())
}

// ServicePublicKeys encodes the test public keys of services as SERVICE_TOKEN_PUBLIC_KEYS expects.
func ServicePublicKeys(services ...string) string {
	return servicetoken.FormatPublicKeys(publicKeys(services))
}

// ServiceSigner returns a service-token signer for service holding its test key.
func ServiceSigner(service string) *servicetoken.Signer {
	return servicetoken.NewSigner(serviceKey(service), service)
}

// ImpostorSigner returns a signer that names service as its caller but holds a key that is not
// service's: what a compromised service trying to pose as another would have.
func ImpostorSigner(service string) *servicetoken.Signer {
	return servicetoken.NewSigner(serviceKey("impostor-of|"+service), service)
}

// ServiceVerifier returns a verifier for audience that trusts exactly callers (their test keys).
func ServiceVerifier(audience string, callers ...string) *servicetoken.Verifier {
	return servicetoken.NewVerifier(audience, publicKeys(callers))
}

func publicKeys(services []string) map[string]ed25519.PublicKey {
	keys := make(map[string]ed25519.PublicKey, len(services))
	for _, service := range services {
		keys[service] = serviceKey(service).Public().(ed25519.PublicKey)
	}
	return keys
}
