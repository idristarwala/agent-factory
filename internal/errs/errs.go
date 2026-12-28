package errs

import "fmt"

type Refused struct {
	Reason string
}

func (e *Refused) Error() string { return e.Reason }

func Refuse(reason string) error { return &Refused{Reason: reason} }

func IsRefused(err error) bool {
	_, ok := err.(*Refused)
	return ok
}

type Conflict struct {
	Reason string
}

func (e *Conflict) Error() string { return e.Reason }

func NewConflict(reason string) error { return &Conflict{Reason: reason} }

func IsConflict(err error) bool {
	_, ok := err.(*Conflict)
	return ok
}

func Errorf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}
