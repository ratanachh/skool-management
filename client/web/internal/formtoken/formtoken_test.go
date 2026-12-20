package formtoken_test

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

func TestFormToken_ConcurrentConsume(t *testing.T) {
	const goroutines = 100
	userID := "usr-123"
	form := "invoice.payment"
	resourceID := "inv-456"

	token := formtoken.Issue(userID, form, resourceID)
	if token == "" {
		t.Fatal("expected non-empty token")
	}

	var successCount int32
	var wg sync.WaitGroup
	wg.Add(goroutines)

	start := make(chan struct{})

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			<-start
			if formtoken.Consume(userID, form, resourceID, token) {
				atomic.AddInt32(&successCount, 1)
			}
		}()
	}

	close(start)
	wg.Wait()

	if count := atomic.LoadInt32(&successCount); count != 1 {
		t.Fatalf("expected exactly 1 successful consume among %d concurrent callers, got %d", goroutines, count)
	}

	// Any subsequent consume must fail
	if formtoken.Consume(userID, form, resourceID, token) {
		t.Fatal("token was consumed a second time, expected false")
	}
}

func TestFormToken_BindingValidation(t *testing.T) {
	userID := "usr-alice"
	form := "payroll.approve"
	resourceID := "run-789"

	t.Run("wrong user fails", func(t *testing.T) {
		tok := formtoken.Issue(userID, form, resourceID)
		if formtoken.Consume("usr-bob", form, resourceID, tok) {
			t.Fatal("consume succeeded with wrong user")
		}
	})

	t.Run("wrong form fails", func(t *testing.T) {
		tok := formtoken.Issue(userID, form, resourceID)
		if formtoken.Consume(userID, "invoice.payment", resourceID, tok) {
			t.Fatal("consume succeeded with wrong form")
		}
	})

	t.Run("wrong resourceID fails", func(t *testing.T) {
		tok := formtoken.Issue(userID, form, resourceID)
		if formtoken.Consume(userID, form, "run-999", tok) {
			t.Fatal("consume succeeded with wrong resourceID")
		}
	})

	t.Run("unknown or empty token fails", func(t *testing.T) {
		if formtoken.Consume(userID, form, resourceID, "") {
			t.Fatal("empty token should not consume")
		}
		if formtoken.Consume(userID, form, resourceID, "non-existent-token") {
			t.Fatal("non-existent token should not consume")
		}
	})

	t.Run("happy path succeeds once", func(t *testing.T) {
		tok := formtoken.Issue(userID, form, resourceID)
		if !formtoken.Consume(userID, form, resourceID, tok) {
			t.Fatal("valid consume failed")
		}
		if formtoken.Consume(userID, form, resourceID, tok) {
			t.Fatal("replay consume succeeded, expected failure")
		}
	})
}

func TestFormToken_Expiry(t *testing.T) {
	store := formtoken.NewStore(20*time.Millisecond, 100)
	tok := store.Issue("u1", "f1", "r1")

	time.Sleep(30 * time.Millisecond)

	if store.Consume("u1", "f1", "r1", tok) {
		t.Fatal("expired token consumed successfully, expected false")
	}
}

func TestFormToken_CapacityCap(t *testing.T) {
	maxTokens := 5
	store := formtoken.NewStore(time.Hour, maxTokens)

	for i := 0; i < 10; i++ {
		store.Issue("u", "f", "r")
	}

	if store.Len() > maxTokens {
		t.Fatalf("store length %d exceeded maxTokens %d", store.Len(), maxTokens)
	}
}

// A caller may pass strings that alias a buffer it reuses, as Fiber's request values do.
func TestFormTokenKeepsItsOwnCopyOfEveryValue(t *testing.T) {
	for _, reused := range []string{"user", "form", "resource"} {
		t.Run(reused, func(t *testing.T) {
			store := formtoken.NewStore(time.Minute, 10)
			buffers := map[string][]byte{"user": []byte("usr-1"), "form": []byte("f-one"), "resource": []byte("res-1")}
			alias := func(name string) string { return unsafe.String(&buffers[name][0], len(buffers[name])) }
			issue := func() string { return store.Issue(alias("user"), alias("form"), alias("resource")) }

			valid, crossed := issue(), issue()
			copy(buffers[reused], "xxxxx")

			if store.Consume(alias("user"), alias("form"), alias("resource"), crossed) {
				t.Error("token accepted for the value that overwrote the buffer")
			}
			if !store.Consume("usr-1", "f-one", "res-1", valid) {
				t.Error("token refused for the values it was issued for")
			}
		})
	}
}

// A claimed token is taken while the submit runs. Released after a refused submit, the same token
// works for the retry; never released (the submit succeeded), it stays spent.
func TestFormToken_ClaimAndRelease(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		release   int
		wantRetry bool
	}{
		{name: "a released token can be sent again", release: 1, wantRetry: true},
		{name: "a token that is not released stays spent", release: 0, wantRetry: false},
		{name: "releasing twice gives the token back only once", release: 2, wantRetry: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := formtoken.NewStore(time.Hour, 100)
			tok := store.Issue("u1", "fees", "admin")

			release, ok := store.Claim("u1", "fees", "admin", tok)
			if !ok {
				t.Fatal("expected the first claim to succeed")
			}
			if _, again := store.Claim("u1", "fees", "admin", tok); again {
				t.Fatal("a token being submitted must refuse a second, concurrent submit")
			}
			for i := 0; i < tt.release; i++ {
				release()
			}
			if got := store.Consume("u1", "fees", "admin", tok); got != tt.wantRetry {
				t.Fatalf("retry with the same token: got %v, want %v", got, tt.wantRetry)
			}
			if store.Consume("u1", "fees", "admin", tok) {
				t.Fatal("the token was accepted after its successful use")
			}
		})
	}
}

func TestFormToken_ClaimRefusesWhatConsumeRefuses(t *testing.T) {
	t.Parallel()
	store := formtoken.NewStore(time.Hour, 100)

	tests := []struct {
		name  string
		token func() string
		user  string
	}{
		{name: "empty token", token: func() string { return "" }, user: "u1"},
		{name: "unknown token", token: func() string { return "nope" }, user: "u1"},
		{name: "token of another user", token: func() string { return store.Issue("u2", "fees", "admin") }, user: "u1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			release, ok := store.Claim(tt.user, "fees", "admin", tt.token())
			if ok {
				t.Fatal("expected the claim to be refused")
			}
			release() // a refused claim's release does nothing and must be safe to call
		})
	}
}

func TestFormToken_ReleasedTokenKeepsItsExpiry(t *testing.T) {
	t.Parallel()
	store := formtoken.NewStore(20*time.Millisecond, 100)
	tok := store.Issue("u1", "f1", "r1")

	release, ok := store.Claim("u1", "f1", "r1", tok)
	if !ok {
		t.Fatal("expected the claim to succeed")
	}
	time.Sleep(30 * time.Millisecond)
	release()

	if store.Consume("u1", "f1", "r1", tok) {
		t.Fatal("a release must not extend the token's life")
	}
}

func TestFormToken_PackageClaim(t *testing.T) {
	t.Parallel()
	tok := formtoken.Issue("u-pkg", "fees", "admin")
	release, ok := formtoken.Claim("u-pkg", "fees", "admin", tok)
	if !ok {
		t.Fatal("expected the claim to succeed")
	}
	release()
	if !formtoken.Consume("u-pkg", "fees", "admin", tok) {
		t.Fatal("expected the released token to be accepted")
	}
}

// The token string a handler claims with aliases Fiber's request buffer, which the next request
// overwrites before the release runs.
func TestFormToken_ReleaseKeepsItsOwnCopyOfTheToken(t *testing.T) {
	t.Parallel()
	store := formtoken.NewStore(time.Minute, 10)
	tok := store.Issue("u1", "f1", "r1")
	buf := []byte(tok)
	aliased := unsafe.String(&buf[0], len(buf))

	release, ok := store.Claim("u1", "f1", "r1", aliased)
	if !ok {
		t.Fatal("expected the claim to succeed")
	}
	copy(buf, strings.Repeat("x", len(buf)))
	release()

	if !store.Consume("u1", "f1", "r1", tok) {
		t.Fatal("the released token was stored under the overwritten buffer")
	}
}

func TestFormToken_UseStoreForTestSwapsThePackageStoreAndRestoresIt(t *testing.T) {
	before := formtoken.Issue("u1", "f1", "r1")

	store := formtoken.NewStore(time.Hour, 1)
	restore := formtoken.UseStoreForTest(store)
	swapped := formtoken.Issue("u1", "f1", "r1")
	if store.Len() != 1 {
		t.Fatalf("package Issue wrote %d tokens to the swapped store, want 1", store.Len())
	}
	if formtoken.Consume("u1", "f1", "r1", before) {
		t.Fatal("a token of the previous store was accepted while the swapped store is in use")
	}
	restore()

	if formtoken.Consume("u1", "f1", "r1", swapped) {
		t.Fatal("a token of the swapped store was accepted after restore")
	}
	if !formtoken.Consume("u1", "f1", "r1", before) {
		t.Fatal("restore did not bring back the previous store and its tokens")
	}
}
