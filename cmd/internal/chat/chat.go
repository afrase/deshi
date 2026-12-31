// Package chat shares input conventions between the screen and command line.
package chat

import (
	"errors"
	"fmt"
	"strings"

	"github.com/afrase/deshi"
)

// SplitModel splits on the first slash. A model ID can itself contain slashes.
func SplitModel(name string) (connection, model string, ok bool) {
	connection, model, _ = strings.Cut(name, "/")
	return connection, model, connection != "" && model != ""
}

// PromptError says what helps if the prompt names a skill that can't be used.
func PromptError(err error) error {
	refused, ok := errors.AsType[*deshi.SkillError](err)
	switch {
	case !ok:
		return err
	case refused.Off:
		return fmt.Errorf("%w. This turns it on: deshi skills on %s", err, refused.Name)
	default:
		return fmt.Errorf("%w. The skill is in %s", err, refused.File)
	}
}
