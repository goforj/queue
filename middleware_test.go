package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/goforj/queue/internal/job"
)

type middlewareRateLimiterFunc func(context.Context, string) (bool, time.Duration, error)

// Allow invokes the test rate-limiter function.
func (f middlewareRateLimiterFunc) Allow(ctx context.Context, key string) (bool, time.Duration, error) {
	return f(ctx, key)
}

type middlewareLockerFunc func(context.Context, string, time.Duration) (Lock, bool, error)

// Acquire invokes the test locker function.
func (f middlewareLockerFunc) Acquire(ctx context.Context, key string, ttl time.Duration) (Lock, bool, error) {
	return f(ctx, key, ttl)
}

type middlewareTestLock struct {
	release func(context.Context) error
}

// Release invokes the test lock release function.
func (l *middlewareTestLock) Release(ctx context.Context) error {
	return l.release(ctx)
}

// TestSkipWhenBranches pins pass-through and suppression behavior for every predicate outcome.
func TestSkipWhenBranches(t *testing.T) {
	message := NewMessage("reports:build", []byte(`{"id":7}`))
	nextErr := errors.New("next failed")

	tests := []struct {
		name       string
		predicate  func(context.Context, Message) bool
		wantErr    error
		wantCalled bool
	}{
		{name: "nil predicate", wantErr: nextErr, wantCalled: true},
		{name: "false predicate", predicate: func(context.Context, Message) bool { return false }, wantErr: nextErr, wantCalled: true},
		{name: "true predicate", predicate: func(context.Context, Message) bool { return true }, wantCalled: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			called := false
			err := (SkipWhen{Predicate: test.predicate}).Handle(context.Background(), message, func(context.Context, Message) error {
				called = true
				return nextErr
			})
			if err != test.wantErr {
				t.Fatalf("handle error = %v, want exact error %v", err, test.wantErr)
			}
			if called != test.wantCalled {
				t.Fatalf("next called = %t, want %t", called, test.wantCalled)
			}
		})
	}
}

// TestFailOnErrorBranches pins successful, retryable, and permanent error paths.
func TestFailOnErrorBranches(t *testing.T) {
	message := NewMessage("reports:build", nil)
	nextErr := errors.New("next failed")

	t.Run("success bypasses predicate", func(t *testing.T) {
		predicateCalled := false
		middleware := FailOnError{When: func(error) bool {
			predicateCalled = true
			return true
		}}
		if err := middleware.Handle(context.Background(), message, func(context.Context, Message) error { return nil }); err != nil {
			t.Fatalf("handle success: %v", err)
		}
		if predicateCalled {
			t.Fatal("predicate called for successful execution")
		}
	})

	t.Run("unmatched error remains unchanged", func(t *testing.T) {
		middleware := FailOnError{When: func(error) bool { return false }}
		if err := middleware.Handle(context.Background(), message, func(context.Context, Message) error { return nextErr }); err != nextErr {
			t.Fatalf("handle error = %v, want exact error %v", err, nextErr)
		}
	})

	for _, test := range []struct {
		name string
		when func(error) bool
	}{
		{name: "nil predicate"},
		{name: "matched predicate", when: func(error) bool { return true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (FailOnError{When: test.when}).Handle(context.Background(), message, func(context.Context, Message) error { return nextErr })
			if !IsPermanent(err) {
				t.Fatalf("handle error = %v, want permanent classification", err)
			}
			if !errors.Is(err, nextErr) {
				t.Fatalf("handle error = %v, want wrapped error %v", err, nextErr)
			}
		})
	}
}

// TestRateLimitBranches pins key resolution, limiter failures, denial, and pass-through behavior.
func TestRateLimitBranches(t *testing.T) {
	message := NewMessage("reports:build", nil)
	nextErr := errors.New("next failed")
	limiterErr := errors.New("limiter failed")

	t.Run("nil limiter", func(t *testing.T) {
		called := false
		err := (RateLimit{}).Handle(context.Background(), message, func(context.Context, Message) error {
			called = true
			return nextErr
		})
		if err != nextErr || !called {
			t.Fatalf("handle result = (%v, %t), want exact next error and call", err, called)
		}
	})

	for _, test := range []struct {
		name    string
		key     func(context.Context, Message) string
		wantKey string
	}{
		{name: "default key", wantKey: "reports:build"},
		{name: "empty resolved key", key: func(context.Context, Message) string { return "" }, wantKey: "reports:build"},
		{name: "custom key", key: func(context.Context, Message) string { return "tenant:17" }, wantKey: "tenant:17"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var gotKey string
			limiter := middlewareRateLimiterFunc(func(_ context.Context, key string) (bool, time.Duration, error) {
				gotKey = key
				return true, time.Second, nil
			})
			err := (RateLimit{Key: test.key, Limiter: limiter}).Handle(context.Background(), message, func(context.Context, Message) error { return nextErr })
			if err != nextErr {
				t.Fatalf("handle error = %v, want exact next error %v", err, nextErr)
			}
			if gotKey != test.wantKey {
				t.Fatalf("limiter key = %q, want %q", gotKey, test.wantKey)
			}
		})
	}

	t.Run("limiter error", func(t *testing.T) {
		called := false
		limiter := middlewareRateLimiterFunc(func(context.Context, string) (bool, time.Duration, error) {
			return false, 0, limiterErr
		})
		err := (RateLimit{Limiter: limiter}).Handle(context.Background(), message, func(context.Context, Message) error {
			called = true
			return nil
		})
		if err != limiterErr || called {
			t.Fatalf("handle result = (%v, %t), want exact limiter error without next call", err, called)
		}
	})

	t.Run("denied", func(t *testing.T) {
		called := false
		limiter := middlewareRateLimiterFunc(func(context.Context, string) (bool, time.Duration, error) {
			return false, time.Second, nil
		})
		err := (RateLimit{Limiter: limiter}).Handle(context.Background(), message, func(context.Context, Message) error {
			called = true
			return nil
		})
		if err != ErrRateLimited || called {
			t.Fatalf("handle result = (%v, %t), want exact ErrRateLimited without next call", err, called)
		}
	})
}

// TestWithoutOverlappingBranches pins key resolution, acquisition outcomes, and release behavior.
func TestWithoutOverlappingBranches(t *testing.T) {
	message := NewMessage("reports:build", nil)
	nextErr := errors.New("next failed")
	lockerErr := errors.New("locker failed")
	releaseErr := errors.New("release failed")

	t.Run("nil locker", func(t *testing.T) {
		called := false
		err := (WithoutOverlapping{}).Handle(context.Background(), message, func(context.Context, Message) error {
			called = true
			return nextErr
		})
		if err != nextErr || !called {
			t.Fatalf("handle result = (%v, %t), want exact next error and call", err, called)
		}
	})

	t.Run("acquire error uses default key", func(t *testing.T) {
		var gotKey string
		locker := middlewareLockerFunc(func(_ context.Context, key string, _ time.Duration) (Lock, bool, error) {
			gotKey = key
			return nil, false, lockerErr
		})
		err := (WithoutOverlapping{Locker: locker}).Handle(context.Background(), message, func(context.Context, Message) error { return nil })
		if err != lockerErr || gotKey != "reports:build" {
			t.Fatalf("handle result = (%v, %q), want exact locker error and default key", err, gotKey)
		}
	})

	t.Run("denied uses default for empty resolved key", func(t *testing.T) {
		called := false
		var gotKey string
		locker := middlewareLockerFunc(func(_ context.Context, key string, _ time.Duration) (Lock, bool, error) {
			gotKey = key
			return nil, false, nil
		})
		err := (WithoutOverlapping{
			Key:    func(context.Context, Message) string { return "" },
			Locker: locker,
		}).Handle(context.Background(), message, func(context.Context, Message) error {
			called = true
			return nil
		})
		if err != ErrOverlapping || called || gotKey != "reports:build" {
			t.Fatalf("handle result = (%v, %t, %q), want exact ErrOverlapping, no next call, and default key", err, called, gotKey)
		}
	})

	t.Run("acquired custom key releases after next", func(t *testing.T) {
		const ttl = 3 * time.Second
		var gotKey string
		var gotTTL time.Duration
		released := false
		lock := &middlewareTestLock{release: func(context.Context) error {
			released = true
			return releaseErr
		}}
		locker := middlewareLockerFunc(func(_ context.Context, key string, requestedTTL time.Duration) (Lock, bool, error) {
			gotKey = key
			gotTTL = requestedTTL
			return lock, true, nil
		})
		err := (WithoutOverlapping{
			Key:    func(context.Context, Message) string { return "tenant:17" },
			TTL:    ttl,
			Locker: locker,
		}).Handle(context.Background(), message, func(context.Context, Message) error { return nextErr })
		if err != nextErr {
			t.Fatalf("handle error = %v, want exact next error %v", err, nextErr)
		}
		if gotKey != "tenant:17" || gotTTL != ttl || !released {
			t.Fatalf("lock lifecycle = (%q, %s, %t), want custom key, ttl, and release", gotKey, gotTTL, released)
		}
	})
}

// TestRetryPolicyPassesThroughUnchanged verifies retry ownership stays with the worker runtime.
func TestRetryPolicyPassesThroughUnchanged(t *testing.T) {
	type contextKey struct{}

	wantErr := errors.New("next failed")
	wantMessage := NewMessage("reports:build", []byte(`{"id":7}`))
	ctx := context.WithValue(context.Background(), contextKey{}, "request")
	called := false
	err := (RetryPolicy{}).Handle(ctx, wantMessage, func(gotContext context.Context, gotMessage Message) error {
		called = true
		if got := gotContext.Value(contextKey{}); got != "request" {
			t.Errorf("context value = %v, want request", got)
		}
		if gotMessage.JobType != wantMessage.JobType || string(gotMessage.PayloadBytes()) != string(wantMessage.PayloadBytes()) {
			t.Errorf("message = %+v, want unchanged message %+v", gotMessage, wantMessage)
		}
		return wantErr
	})
	if err != wantErr || !called {
		t.Fatalf("handle result = (%v, %t), want exact next error and call", err, called)
	}
}

// TestMiddlewaresToJobPreservesNilAndFiltersNilEntries verifies optional middleware lists compose safely.
func TestMiddlewaresToJobPreservesNilAndFiltersNilEntries(t *testing.T) {
	if converted := middlewaresToJob(nil); converted != nil {
		t.Fatalf("nil middleware conversion = %#v, want nil", converted)
	}

	called := false
	middleware := MiddlewareFunc(func(ctx context.Context, message Message, next Next) error {
		called = true
		return next(ctx, message)
	})
	converted := middlewaresToJob([]Middleware{nil, middleware, nil})
	if len(converted) != 1 {
		t.Fatalf("converted middleware count = %d, want 1", len(converted))
	}
	if err := converted[0].Handle(context.Background(), job.NewContext(1, "", "", 0, "reports:build", nil), func(context.Context, job.Context) error { return nil }); err != nil {
		t.Fatalf("run converted middleware: %v", err)
	}
	if !called {
		t.Fatal("non-nil middleware was not retained")
	}
}
