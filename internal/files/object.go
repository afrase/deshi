package files

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/afrase/deshi/internal/orderedjson"
)

// ByteOrder is what some editors put at the start of a file.
const ByteOrder = "\xef\xbb\xbf"

// ErrDeadLink is for a file that is there and leads nowhere. What it leads to may
// only be away for now, as on a disk that isn't there.
var ErrDeadLink = errors.New("it is a link to nothing")

// ParseObject reads a file with a JSON object of at most so many bytes. Of two
// fields with one name the last counts, as for every program that reads JSON.
func ParseObject(r io.Reader, most int64) (orderedjson.Object, error) {
	data, err := io.ReadAll(io.LimitReader(r, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > most {
		return nil, fmt.Errorf("it is larger than %d KB", most>>10)
	}
	data = bytes.TrimPrefix(data, []byte(ByteOrder))
	if err := CheckJSON(data); err != nil {
		return nil, err
	}
	return orderedjson.ParseObject(data)
}

// CheckJSON says in which line something is wrong.
func CheckJSON(data []byte) error {
	var valid json.RawMessage
	err := json.Unmarshal(data, &valid)
	if at, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Errorf("line %d is not JSON: %w", bytes.Count(data[:min(at.Offset, int64(len(data)))], []byte("\n"))+1, err)
	}
	return err
}

// ReadObject is ParseObject for the file at path. Without one it is empty.
func ReadObject(path string, most int64) (orderedjson.Object, error) {
	f, err := os.Open(path) //nolint:gosec // a file of our own in the caller's folder
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(path); err == nil {
			return nil, fmt.Errorf("%s can't be read: %w", path, ErrDeadLink)
		}
		return orderedjson.Object{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	o, err := ParseObject(f, most)
	if err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", path, err)
	}
	return o, nil
}

// ChangeObject reads the object in the file at path and writes back what do makes
// of it, while no other program does the same with this lock. A file that can't be
// read is left as it is, and so is every one if do fails or gives nil.
func ChangeObject(path, lock string, most int64, do func(orderedjson.Object) (orderedjson.Object, error)) error {
	return Locked(lock, func() error {
		o, err := ReadObject(path, most)
		if err != nil {
			return err
		}
		if o, err = do(o); err != nil || o == nil {
			return err
		}
		raw, err := orderedjson.Encode(o)
		if err != nil {
			return err
		}
		// Some keep such files elsewhere, with a link to them here.
		if target, err := filepath.EvalSymlinks(path); err == nil {
			path = target
		}
		return WriteJSON(path, raw)
	})
}
