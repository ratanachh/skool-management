package formtoken

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// Usage note (DR-6b):
// After a backend error, or a validation error, the handler re-renders the form with a fresh
// token so the user can retry. Only a 2xx consumes the user's intent for good.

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

var defaultStore = NewStore(DefaultTTL, DefaultMaxTokens)

// Issue generates a one-time token bound to userID, form name, and resourceID.
func Issue(userID string, form string, resourceID string) string {
	return defaultStore.Issue(userID, form, resourceID)
}

// Consume atomically verifies and consumes the token.
// Returns true only once if the token exists, is unexpired, and matches user, form, and resourceID.
func Consume(userID string, form string, resourceID string, token string) bool {
	return defaultStore.Consume(userID, form, resourceID, token)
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
	if token == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.tokens[token]
	if !ok {
		return false
	}

	// Always delete immediately so it can never be consumed again
	delete(s.tokens, token)

	if time.Now().After(rec.expiresAt) {
		return false
	}

	if rec.userID != userID || rec.form != form || rec.resourceID != resourceID {
		return false
	}

	return true
}

// Len returns the current number of tokens in the store (for testing).
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tokens)
}
