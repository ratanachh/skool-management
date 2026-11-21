// Package servicetokentest gives tests a fixed gateway identity key pair, so they can mint
// identity assertions the way the API gateway does and verify them the way a service does.
//
// The key pair is public in this repository: never use it outside tests.
package servicetokentest

import (
	"crypto/ed25519"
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
