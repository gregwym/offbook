package service

import "fmt"

// InputError is a problem with what the caller asked for. Its text is written
// for the person or client that sent the request, so every interface may show
// it as is. All other errors are internal.
type InputError struct{ message string }

func (e *InputError) Error() string { return e.message }

func inputError(message string) error { return &InputError{message} }

// NewInputError builds an InputError for the packages below this one.
func NewInputError(format string, args ...any) error {
	return &InputError{fmt.Sprintf(format, args...)}
}
