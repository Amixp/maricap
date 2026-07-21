package cli

import "errors"

const (
	ExitOK            = 0
	ExitRuntime       = 1
	ExitConfiguration = 2
	ExitConnectivity  = 3
	ExitEvidence      = 4
	ExitStalePlan     = 5
	ExitApply         = 6
)

type codedError struct {
	code int
	err  error
}

func (e codedError) Error() string { return e.err.Error() }
func (e codedError) Unwrap() error { return e.err }

func WithExitCode(code int, err error) error {
	if err == nil {
		return nil
	}
	return codedError{code: code, err: err}
}

func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var coded codedError
	if errors.As(err, &coded) {
		return coded.code
	}
	return ExitRuntime
}
