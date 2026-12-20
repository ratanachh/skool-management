// Command vapid-keygen prints a new P-256 VAPID key pair for Web Push as environment variables
// on stdout and writes no files. See docs/arch/adr/002-web-push-library.md.
package main

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
)

func main() {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		log.Fatalf("vapid-keygen: %v", err)
	}
	pubEncoded := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	privEncoded := base64.RawURLEncoding.EncodeToString(priv.Bytes())
	fmt.Printf("WEBPUSH_VAPID_PUBLIC_KEY=%s\n", pubEncoded)
	fmt.Printf("WEBPUSH_VAPID_PRIVATE_KEY=%s\n", privEncoded)
}
