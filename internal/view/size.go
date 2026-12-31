package view

import "github.com/afrase/deshi/internal/log"

const (
	tokenBytes = 3 // to a token, on the high side for text
	// ImageTokens is what an image counts for, whatever its size.
	ImageTokens = 3_000
)

// Tokens estimates how large a request with all that the model is sent now
// would be: what the server counted at its last reply, and what came after
// that by its bytes.
func Tokens(records []log.Record) int64 {
	b, _ := build(records) // of a chat that makes no request, what there is
	return b.tokens(records)
}

func (b *builder) tokens(records []log.Record) int64 {
	if b.size.tokens == 0 {
		if s, ok := sessionOf(records); ok {
			b.size.bytes += int64(len(s.System))
			for _, tool := range s.Offered() {
				b.size.bytes += int64(len(tool.Description) + len(tool.Schema))
			}
		}
	}
	return b.size.tokens + b.size.images*ImageTokens + b.size.bytes/tokenBytes
}

// size is how much has been said: what a server has counted, and what came
// after that.
type size struct{ tokens, bytes, images int64 }

// counted takes the server's own count of all up to here, the last reply too.
// It says no if there is none: some servers send zeros.
func (s *size) counted(u *log.Usage) bool {
	if u == nil || u.Input+u.CacheRead+u.CacheWrite == 0 {
		return false
	}
	*s = size{tokens: u.Input + u.CacheRead + u.CacheWrite + u.Output}
	return true
}

func (s *size) reply(r Reply) {
	if r.Raw != nil && !r.NoReasoning {
		s.bytes += int64(len(r.Raw))
		return
	}
	s.bytes += int64(len(r.Text))
	for _, c := range r.Calls {
		s.bytes += int64(len(c.Command) + len(c.Description) + len(c.Input))
	}
}

func (s *size) parts(parts []Part) {
	for _, p := range parts {
		s.bytes += int64(len(p.Text))
		if p.Image != nil {
			s.images++
		}
	}
}

// TextTokens estimates isolated text when no server count is available.
func TextTokens(bytes int) int64 { return (int64(bytes) + tokenBytes - 1) / tokenBytes }

// CompactAt is the token count above which the harness makes room for a
// reply, or zero for an unknown window.
func CompactAt(window int64) int64 {
	return window - min(max(window*15/100, 16_000), window/4)
}
