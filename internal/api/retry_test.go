package api

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRetry(t *testing.T) {
	for name, c := range map[string]struct {
		err   *Error
		waits []int // seconds, at most
	}{
		"overloaded":       {&Error{Kind: Overloaded}, []int{1, 2, 4, 8, 16, 30, 30}},
		"rate limit":       {&Error{Kind: RateLimit}, []int{1, 2, 4, 8, 16, 30, 30}},
		"a server's fault": {&Error{Kind: ServerError}, []int{1, 2, 4, 8, 16, 30, 30}},
		"unreachable":      {&Error{Kind: Unreachable}, []int{1, 2, 4, 8, 16, 30, 30}},
		"broken":           {&Error{Kind: Broken}, []int{1, 2}},
		"don't":            {&Error{Kind: Overloaded, NoRetry: true}, nil},
		"too long a wait":  {&Error{Kind: RateLimit, RetryAfter: 61 * time.Second}, nil},
		"no key":           {&Error{Kind: NoKey}, nil},
		"key store":        {&Error{Kind: KeyStore}, nil},
		"key refused":      {&Error{Kind: KeyRefused}, nil},
		"no money":         {&Error{Kind: NoMoney}, nil},
		"not allowed":      {&Error{Kind: NotAllowed}, nil},
		"not found":        {&Error{Kind: NotFound}, nil},
		"too big":          {&Error{Kind: TooBig}, nil},
		"refused":          {&Error{Kind: Refused}, nil},
		"certificate":      {&Error{Kind: Certificate}, nil},
	} {
		var r Retry
		var waits []int
		for {
			wait, again := r.Next(c.err, false)
			if !again {
				break
			}
			n := len(waits)
			if n == len(c.waits) {
				t.Errorf("%s: more than %d tries", name, n+1)
				break
			}
			waits = append(waits, c.waits[n])
			if most := time.Duration(c.waits[n]) * time.Second; wait > most || wait < most*3/4 {
				t.Errorf("%s: wait %d is %s", name, n+1, wait)
			}
		}
		if _, again := r.Next(c.err, false); again {
			t.Errorf("%s: after the last try there is another one", name)
		}
		if !slices.Equal(waits, c.waits) {
			t.Errorf("%s: %d waits", name, len(waits))
		}
	}
}

func TestRetryObeysTheServer(t *testing.T) {
	var r Retry
	for range maxTries - 1 {
		if wait, again := r.Next(&Error{Kind: RateLimit, RetryAfter: time.Minute}, false); wait != time.Minute || !again {
			t.Fatalf("got %s, %v", wait, again)
		}
	}
	if _, again := r.Next(&Error{Kind: RateLimit, RetryAfter: time.Minute}, false); again {
		t.Error("it goes on forever")
	}
	if _, again := new(Retry).Next(errors.New("a fault"), true); again {
		t.Error("a fault of our own is tried again")
	}
}

func TestRetryAfterSleep(t *testing.T) {
	var r Retry
	for range maxTries {
		if wait, again := r.Next(&Error{Kind: Broken}, true); !again || wait > time.Second {
			t.Fatalf("got %s, %v", wait, again)
		}
	}
	tries := 1
	for ; tries < 100; tries++ {
		if _, again := r.Next(&Error{Kind: Broken}, true); !again {
			break
		}
	}
	if tries != maxBreaks {
		t.Errorf("after that it broke %d times", tries)
	}
}
