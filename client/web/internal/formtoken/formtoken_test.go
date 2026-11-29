package formtoken_test

import (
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
