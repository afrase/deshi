package signin

import (
	"regexp"
	"strings"
)

// bearer finds the first Bearer challenge, possibly beside other schemes
// on the same line. A bare Bearer still asks for sign-in.
func bearer(headers []string) map[string]string {
	for _, header := range headers {
		var params map[string]string
		for rest := strings.TrimSpace(header); rest != ""; {
			part, tail, ok := challengePart(rest)
			if !ok {
				return nil
			}
			rest = strings.TrimSpace(tail)
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, after := token(part)
			// A comma can separate challenges or parameters. Only a
			// parameter has an equals sign after its first token.
			if !strings.HasPrefix(after, "=") {
				if params != nil {
					return params
				}
				if !strings.EqualFold(name, "Bearer") {
					continue
				}
				params = map[string]string{}
				if after == "" {
					continue
				}
				name, after = token(after)
			}
			if params != nil && !parameter(params, name, after) {
				return nil
			}
		}
		if params != nil {
			return params
		}
	}
	return nil
}

// challengePart splits at the next comma outside a quoted string.
func challengePart(s string) (part, rest string, ok bool) {
	quoted := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case ',':
			if !quoted {
				return s[:i], s[i+1:], true
			}
		}
	}
	return s, "", !quoted
}

func token(s string) (name, rest string) {
	end := strings.IndexAny(s, " \t=")
	if end < 0 {
		return s, ""
	}
	return s[:end], strings.TrimLeft(s[end:], " \t")
}

// Parameter names are HTTP tokens.
var parameterToken = regexp.MustCompile("^[a-zA-Z0-9!#$%&'*+.^_`|~-]+$")

func parameter(params map[string]string, name, after string) bool {
	name = strings.ToLower(name)
	if !parameterToken.MatchString(name) || !strings.HasPrefix(after, "=") {
		return false
	}
	value := strings.TrimSpace(after[1:])
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		// HTTP quoted-pair removes the backslash, unlike a Go escape.
		var b strings.Builder
		for i := 1; i < len(value)-1; i++ {
			if value[i] == '"' {
				return false
			}
			if value[i] == '\\' {
				i++
			}
			b.WriteByte(value[i])
		}
		value = b.String()
	} else if value == "" || strings.ContainsAny(value, "\"\\\r\n") {
		return false
	}
	// Some servers omit the quotes around a list of scopes or an error
	// description. A comma ends the value, not a space. For repeated
	// parameters, keep the last value.
	params[name] = value
	return true
}
