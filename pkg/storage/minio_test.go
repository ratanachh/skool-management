package storage_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/storage"
)

const (
	testAccessKey = "test-access-key"
	testSecretKey = "test-secret-key"
)

// standInStorage answers only the bucket location request a presign makes, so presigning never
// reaches a real store. Any other request is counted.
func standInStorage(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var other atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
			return
		}
		other.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	return server, &other
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

// presignedSignature computes the signature storage expects for a presigned GET link, from the
// link's own query (AWS signature version 4, query form).
func presignedSignature(link *url.URL, secretKey string) string {
	query := link.Query()
	query.Del("X-Amz-Signature")
	canonicalQuery := strings.ReplaceAll(query.Encode(), "+", "%20")
	canonicalRequest := strings.Join([]string{
		http.MethodGet, link.EscapedPath(), canonicalQuery,
		"host:" + link.Host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	credential := strings.SplitN(query.Get("X-Amz-Credential"), "/", 2)
	scope := credential[1]
	digest := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", query.Get("X-Amz-Date"), scope, hex.EncodeToString(digest[:])}, "\n")

	scopeParts := strings.Split(scope, "/")
	key := hmacSHA256([]byte("AWS4"+secretKey), scopeParts[0])
	for _, part := range scopeParts[1:] {
		key = hmacSHA256(key, part)
	}
	return hex.EncodeToString(hmacSHA256(key, stringToSign))
}

// A presigned download link makes storage answer with a download of unknown type, whatever type the
// object was stored with, and both values are inside the signature: a holder who changes or drops
// one gets a link storage refuses.
func TestPresignGetURL_SignsADownloadOfUnknownType(t *testing.T) {
	server, otherRequests := standInStorage(t)
	client, err := storage.NewMinioClient(storage.MinioConfig{
		Endpoint:  strings.TrimPrefix(server.URL, "http://"),
		AccessKey: testAccessKey,
		SecretKey: testSecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := client.PresignGetURL(context.Background(), "skool-private", "t1/documents/common/page.html", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if otherRequests.Load() != 0 {
		t.Errorf("presigning sent %d requests besides the location lookup", otherRequests.Load())
	}

	query := link.Query()
	if got := query.Get("response-content-disposition"); got != "attachment" {
		t.Errorf("response-content-disposition = %q, want attachment", got)
	}
	if got := query.Get("response-content-type"); got != "application/octet-stream" {
		t.Errorf("response-content-type = %q, want application/octet-stream", got)
	}
	if got := query.Get("X-Amz-SignedHeaders"); got != "host" {
		t.Fatalf("X-Amz-SignedHeaders = %q, want host", got)
	}
	signature := query.Get("X-Amz-Signature")
	if got := presignedSignature(link, testSecretKey); got != signature {
		t.Fatalf("recomputed signature %s does not match the link's %s", got, signature)
	}

	tampered := []struct {
		name   string
		change func(url.Values)
	}{
		{name: "shown in place", change: func(q url.Values) { q.Set("response-content-disposition", "inline") }},
		{name: "disposition dropped", change: func(q url.Values) { q.Del("response-content-disposition") }},
		{name: "sent as a page", change: func(q url.Values) { q.Set("response-content-type", "text/html") }},
		{name: "type dropped", change: func(q url.Values) { q.Del("response-content-type") }},
	}
	for _, tt := range tampered {
		t.Run(tt.name, func(t *testing.T) {
			changed := *link
			q := changed.Query()
			tt.change(q)
			changed.RawQuery = q.Encode()
			if presignedSignature(&changed, testSecretKey) == signature {
				t.Error("the link's signature still holds after the change")
			}
		})
	}
}
