package engine

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/gif"
	"image/jpeg"
	pngcodec "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Bound the source before a host decodes or resizes it.
const maxImageSource = 16 << 20

// viewImage runs after the start record, outside the session goroutine. Unlike
// an arbitrary server result, a file the model names must be a picture: never
// keep a copy of an unrelated file in the chat.
func (s *Session) viewImage(input json.RawMessage) (shot, error) {
	var args map[string]string
	if json.Unmarshal(input, &args) != nil || len(args) != 1 || strings.TrimSpace(args["path"]) == "" {
		return shot{}, errors.New("view_image takes one argument, path: the local image file")
	}
	path := args["path"]
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.first.Folder, path)
	}
	data, err := readPicture(path)
	if err != nil {
		return shot{}, err
	}
	picture := s.sized([]Image{{Data: data}}, nil)[0]
	if picture.why != "" {
		return shot{}, fmt.Errorf("cannot view image: %s", picture.why)
	}
	if s.h.config.Fit == nil {
		if err := imageHeader(picture.Image); err != nil {
			return shot{}, fmt.Errorf("cannot read image header: %w", err)
		}
	}
	return picture, nil
}

func readPicture(path string) ([]byte, error) {
	// Opening a FIFO must not wait for a writer. Check the opened file and
	// limit the read too: the file can change while a screenshot is saved.
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0) //nolint:gosec // the model can read local files, as with Bash
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read only
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the path must name a regular file")
	}
	tooBig := errors.New("the image exceeds 16 MiB; crop or resize it first")
	if info.Size() > maxImageSource {
		return nil, tooBig
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImageSource+1))
	if len(data) > maxImageSource {
		return nil, tooBig
	}
	return data, err
}

// Without a host's Fit, check the header without allocating a pixel buffer.
// The standard library recognizes WebP but has no decoder for it.
func imageHeader(i Image) error {
	r := bytes.NewReader(i.Data)
	var err error
	switch i.Type {
	case "image/png":
		_, err = pngcodec.DecodeConfig(r)
	case "image/jpeg":
		_, err = jpeg.DecodeConfig(r)
	case "image/gif":
		_, err = gif.DecodeConfig(r)
	case "image/webp":
		if len(i.Data) < 20 || uint64(binary.LittleEndian.Uint32(i.Data[4:8]))+8 != uint64(len(i.Data)) {
			return io.ErrUnexpectedEOF
		}
	}
	return err
}
