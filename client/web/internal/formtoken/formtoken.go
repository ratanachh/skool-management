package formtoken

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Usage note:
// After a backend error, or a validation error, the user must be able to retry. Only a 2xx consumes
// the user's intent for good. A handler either re-renders the form with a fresh token, or, when the
// form stays open and keeps the token it was rendered with, claims the token with Claim and calls
// the release it returns when the submit was refused.

const (
	// DefaultTTL is the validity window of an issued form token.
	DefaultTTL = 30 * time.Minute
	// DefaultMaxTokens is the upper bound on active tokens stored in memory.
	DefaultMaxTokens = 10000
)

type tokenRecord struct {
	userID     string
	form       string
	resourceID string
	expiresAt  time.Time
}

// Store holds one-time form tokens in memory.
type Store struct {
	mu        sync.Mutex
	tokens    map[string]tokenRecord
	ttl       time.Duration
	maxTokens int
}

// NewStore creates a new token store with custom TTL and capacity.
func NewStore(ttl time.Duration, maxTokens int) *Store {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}
	return &Store{
		tokens:    make(map[string]tokenRecord),
		ttl:       ttl,
		maxTokens: maxTokens,
	}
}

// defaultStore backs Issue, Consume and Claim. It is a pointer so that UseStoreForTest can swap it
// without a data race.
var defaultStore atomic.Pointer[Store]

func init() {
	defaultStore.Store(NewStore(DefaultTTL, DefaultMaxTokens))
}

// UseStoreForTest makes s the store behind Issue, Consume and Claim until the returned restore is
// called, which puts the previous store back. It lets tests in other packages drive handlers
// through an expired token (a store with a short TTL) or an evicted one (a store with a small
// capacity). Production code never calls it. A test that uses it must not run in parallel with
// other tests that issue tokens.
func UseStoreForTest(s *Store) (restore func()) {
	prev := defaultStore.Swap(s)
	return func() { defaultStore.Store(prev) }
}

// Issue generates a one-time token bound to userID, form name, and resourceID.
func Issue(userID string, form string, resourceID string) string {
	return defaultStore.Load().Issue(userID, form, resourceID)
}

// Consume atomically verifies and consumes the token.
// Returns true only once if the token exists, is unexpired, and matches user, form, and resourceID.
func Consume(userID string, form string, resourceID string, token string) bool {
	return defaultStore.Load().Consume(userID, form, resourceID, token)
}

// Claim takes the token as Consume does and returns a release that puts the same token back, with
// its binding and expiry unchanged. While a submit holds the token, a second submit is refused.
// The handler calls release when the submit was refused, so the open form can be sent again with
// the token it holds; after a success it does not, and the token stays spent. Release does
// nothing after its first call, or when the claim was refused.
func Claim(userID string, form string, resourceID string, token string) (release func(), ok bool) {
	return defaultStore.Load().Claim(userID, form, resourceID, token)
}

// Issue generates and stores a new token on this store instance.
func (s *Store) Issue(userID string, form string, resourceID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()

	// Prune expired tokens if reaching capacity
	if len(s.tokens) >= s.maxTokens {
		for k, rec := range s.tokens {
			if now.After(rec.expiresAt) {
				delete(s.tokens, k)
			}
		}
		// If still full after pruning expired, evict oldest / arbitrary entry
		if len(s.tokens) >= s.maxTokens {
			for k := range s.tokens {
				delete(s.tokens, k)
				break
			}
		}
	}

	b := make([]byte, 16)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)

	// The record outlives the request. Fiber's params, cookies and headers alias a buffer that the
	// next request overwrites, so every string kept here is copied.
	s.tokens[tok] = tokenRecord{
		userID:     strings.Clone(userID),
		form:       strings.Clone(form),
		resourceID: strings.Clone(resourceID),
		expiresAt:  now.Add(s.ttl),
	}

	return tok
}

// Consume atomically consumes the token on this store instance.
func (s *Store) Consume(userID string, form string, resourceID string, token string) bool {
	_, ok := s.take(userID, form, resourceID, token)
	return ok
}

// Claim atomically takes the token on this store instance; see the package-level Claim.
func (s *Store) Claim(userID string, form string, resourceID string, token string) (release func(), ok bool) {
	rec, ok := s.take(userID, form, resourceID, token)
	if !ok {
		return func() {}, false
	}
	// The release runs after the request that passed token, whose buffer Fiber may have reused.
	kept := strings.Clone(token)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.tokens[kept] = rec
		})
	}, true
}

// take removes the token and reports whether it was unexpired and bound to userID, form and
// resourceID, returning its record.
func (s *Store) take(userID string, form string, resourceID string, token string) (tokenRecord, bool) {
	if token == "" {
		return tokenRecord{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.tokens[token]
	if !ok {
		return tokenRecord{}, false
	}

	// Always delete immediately so it can never be consumed again
	delete(s.tokens, token)

	if time.Now().After(rec.expiresAt) {
		return tokenRecord{}, false
	}

	if rec.userID != userID || rec.form != form || rec.resourceID != resourceID {
		return tokenRecord{}, false
	}

	return rec, true
}

// Len returns the current number of tokens in the store (for testing).
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tokens)
}
