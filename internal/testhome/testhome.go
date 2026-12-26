// Package testhome keeps tests away from the home folder of whoever runs them.
package testhome

import "os"

// variable says to what a test starts that it has the home folder of that one.
// Some of those are killed, and could not remove another.
const variable = "DESHI_TEST_HOME"

// Use makes a new, empty folder the home folder of this process and of those that
// it starts. A TestMain calls it before anything asks for the home folder, and
// remove when the tests are over.
func Use() (remove func()) {
	if os.Getenv(variable) != "" {
		return func() {}
	}
	home, err := os.MkdirTemp("", "deshi-test-home-")
	if err != nil {
		panic(err) // no test may go on in the real one
	}
	for _, name := range []string{"HOME", variable} {
		if err := os.Setenv(name, home); err != nil {
			panic(err)
		}
	}
	return func() { _ = os.RemoveAll(home) }
}
