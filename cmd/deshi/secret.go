package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// askSecret reads one line. A terminal doesn't show what is typed.
func askSecret(ctx context.Context, std streams, question string) ([]byte, error) {
	fd := int(std.in.Fd())
	before, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil { // it isn't a terminal
		return readUntil(ctx, std.in)
	}
	silent := *before
	silent.Lflag &^= unix.ECHO
	silent.Lflag |= unix.ICANON | unix.ISIG
	if err := unix.IoctlSetTermios(fd, setTermios, &silent); err != nil {
		return nil, err
	}
	defer func() {
		_ = unix.IoctlSetTermios(fd, setTermios, before)
		say(std.err, "")
	}()
	_, _ = io.WriteString(std.err, question) // not before it is silent
	return readUntil(ctx, std.in)
}

// readUntil reads a line, but no longer than ctx lasts.
func readUntil(ctx context.Context, f *os.File) ([]byte, error) {
	type answer struct {
		line []byte
		err  error
	}
	read := make(chan answer, 1)
	go func() {
		line, err := readLine(f)
		read <- answer{line, err}
	}()
	select {
	case a := <-read:
		return a.line, a.err
	case <-ctx.Done(): // the read goes on until the program ends, which is now
		return nil, ctx.Err()
	}
}

func readLine(f *os.File) ([]byte, error) {
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return bytes.TrimSpace(line), err
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	return err == nil
}
