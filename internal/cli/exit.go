package cli

import "fmt"

// ExitError signals that the CLI should terminate with Code without forcing
// os.Exit inside package cli. When Err is nil, main exits silently with Code
// because the command already wrote its diagnostic output.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

func (e *ExitError) Unwrap() error {
	return e.Err
}
