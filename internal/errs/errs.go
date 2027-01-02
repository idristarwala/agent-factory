package errs

import (
	"errors"
	"fmt"
)

type Refused struct {
	Reason string
}

func (e *Refused) Error() string { return e.Reason }

// ErrorType names the error on a trace.
func (e *Refused) ErrorType() string { return "refused" }

func Refuse(reason string) error { return &Refused{Reason: reason} }

func IsRefused(err error) bool {
	var refused *Refused
	return errors.As(err, &refused)
}

type Conflict struct {
	Reason string
}

func (e *Conflict) Error() string { return e.Reason }

// ErrorType names the error on a trace.
func (e *Conflict) ErrorType() string { return "conflict" }

func NewConflict(reason string) error { return &Conflict{Reason: reason} }

func IsConflict(err error) bool {
	var conflict *Conflict
	return errors.As(err, &conflict)
}

type Forbidden struct {
	Reason string
}

func (e *Forbidden) Error() string { return e.Reason }

// ErrorType names the error on a trace.
func (e *Forbidden) ErrorType() string { return "forbidden" }

func NewForbidden(reason string) error { return &Forbidden{Reason: reason} }

func IsForbidden(err error) bool {
	var forbidden *Forbidden
	return errors.As(err, &forbidden)
}

type NotFound struct {
	Reason string
}

func (e *NotFound) Error() string { return e.Reason }

// ErrorType names the error on a trace.
func (e *NotFound) ErrorType() string { return "not_found" }

func NewNotFound(reason string) error { return &NotFound{Reason: reason} }

func IsNotFound(err error) bool {
	var missing *NotFound
	return errors.As(err, &missing)
}

type RateLimited struct {
	Reason string
}

func (e *RateLimited) Error() string { return e.Reason }

// ErrorType names the error on a trace.
func (e *RateLimited) ErrorType() string { return "rate_limit" }

func NewRateLimited(reason string) error { return &RateLimited{Reason: reason} }

func IsRateLimited(err error) bool {
	var limited *RateLimited
	return errors.As(err, &limited)
}

func Errorf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}
