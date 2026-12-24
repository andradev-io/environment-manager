package remote

import (
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/configsrc"
)

// errInvalidConfigAnswer is wrapped by every reason checkConfigAnswer gives.
var errInvalidConfigAnswer = errors.New("invalid config answer")

func invalidConfigAnswer(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errInvalidConfigAnswer, fmt.Sprintf(format, args...))
}

// configKeptCodes are the refusal codes a config.* answer may carry; the hub
// passes them on with its own text. unknown_operation is what
// cleanChildResult makes of an older child's answer.
var configKeptCodes = map[string]bool{
	CodeNotGranted:       true,
	CodeReadOnly:         true,
	CodeSecretProfile:    true,
	CodeSourceLocal:      true,
	CodeInvalidRequest:   true,
	CodeConfigFailed:     true,
	CodeUnknownOperation: true,
}

// checkConfigAnswer is the hub's whole check of a child's answer to a
// config.* job (phase G, section 4.7), run in Hub.result after
// cleanChildResult and before anything else reads the answer. It returns the
// result the hub passes on: an OK answer with its Config block only; a kept
// refusal (a code of configKeptCodes, or a detach answered NotFound) with
// ConfigErrorText in place of the child's text and no block; for anything
// else only CodeInvalidAnswer and its text. The error (nil when valid) names
// fields only, never the child's text, and may be logged.
func checkConfigAnswer(job Job, res Result) (Result, error) {
	if err := configAnswerError(job, res); err != nil {
		return Result{Code: CodeInvalidAnswer, Error: ConfigErrorText(CodeInvalidAnswer)}, err
	}
	switch {
	case res.OK:
		c := *res.Config
		return Result{OK: true, Config: &c}, nil
	case res.NotFound:
		return Result{NotFound: true, Error: ConfigErrorText(configCodeNotFound)}, nil
	}
	return Result{Code: res.Code, Error: ConfigErrorText(res.Code)}, nil
}

// configAnswerError returns why res is not a valid answer to job, or nil.
func configAnswerError(job Job, res Result) error {
	attach := job.Op == OpConfigAttach
	if res.NotFound && (attach || res.OK || res.Code != "") {
		return invalidConfigAnswer("notFound")
	}
	if !res.OK {
		if res.NotFound || configKeptCodes[res.Code] {
			return nil
		}
		return invalidConfigAnswer("code")
	}
	if res.Code != "" {
		return invalidConfigAnswer("code")
	}
	c := res.Config
	if c == nil {
		return invalidConfigAnswer("config")
	}
	if attach {
		return attachAnswerError(c)
	}
	if c.SetBy != "" || c.KeyState != "" || c.NeedsAccept {
		return invalidConfigAnswer("config.setBy, config.keyState or config.needsAccept")
	}
	return nil
}

// attachAnswerError checks the block of an OK attach answer: a key state the
// login record can give, who set the source, and "local" only for an equal
// source the person set, left as it was.
func attachAnswerError(c *ConfigResult) error {
	switch c.KeyState {
	case configsrc.KeyStored, configsrc.KeyMissing:
	default:
		return invalidConfigAnswer("config.keyState")
	}
	switch c.SetBy {
	case ConfigSetByParent:
	case ConfigSetByLocal:
		if c.Changed || c.NeedsAccept {
			return invalidConfigAnswer("config.setBy")
		}
	default:
		return invalidConfigAnswer("config.setBy")
	}
	return nil
}
