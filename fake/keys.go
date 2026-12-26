package fake

import (
	"testing"

	"github.com/afrase/deshi/internal/keys"
)

// KeysInMemory keeps the keys of all harnesses in memory for as long as the test
// program runs, whatever their homes. The system's key store, with the keys of
// whoever runs the tests, is out of reach from then on. Call it first in TestMain:
//
//	func TestMain(m *testing.M) {
//		fake.KeysInMemory(m)
//		m.Run()
//	}
//
// It panics in a program that is no test.
func KeysInMemory(*testing.M) {
	onlyInTests()
	keys.InMemory()
}

// LockKeys has the key store refuse to read or keep a key until the test ends, as
// one does that the user has locked. What a harness has read before, it still
// knows. The keys are in memory from then on, as after KeysInMemory.
func LockKeys(tb testing.TB) {
	tb.Helper()
	onlyInTests()
	keys.InMemory().Locked(tb)
}

func onlyInTests() {
	if !testing.Testing() {
		panic("the keys may be kept in memory only by a test")
	}
}
