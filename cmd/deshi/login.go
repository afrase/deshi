package main

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"syscall"

	"github.com/afrase/deshi"
)

// signIn has the user sign in to a server, and then looks whether it works.
func signIn(ctx context.Context, harness *deshi.Harness, folder, name string, std streams) error {
	err := harness.SignIn(ctx, folder, name, func(address string) error {
		say(std.err, "Sign in to "+name+" in the browser. If it does not open, go to this address on this machine:\n\n"+address+"\n")
		if err := browse(address); err != nil {
			say(std.err, "The browser did not open: "+err.Error())
		}
		return nil // the user can still go there
	})
	if err != nil && !errors.Is(err, deshi.ErrNotKept) {
		return err
	}
	if err != nil {
		return errors.Join(err, checkServers(ctx, harness, folder, []string{name}, std))
	}
	return checkServers(ctx, harness, folder, []string{name}, std)
}

// browse opens an address in the user's browser. The address is one argument of
// a program and never goes through a shell. The library has checked that it is one
// for the web, so it can't be taken for a flag either.
//
// The browser may be started by this, so it gets a session of its own: a Control+C
// here is not for it.
func browse(address string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	}
	cmd := exec.Command(program, address) //nolint:gosec,noctx // the address is for this, and the browser stays when the command ends
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		defer func() { _ = recover() }()
		_ = cmd.Wait() // what it says of itself is of no use here
	}()
	return nil
}
