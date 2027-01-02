// Package target is the public action-target API. Integrators implement Target
// and register it through pkg/factory without importing internal packages.
package target

import intern "github.com/idristarwala/agent-factory/internal/target"

type (
	// Target is an outside system that can apply an approved change.
	Target = intern.Target
	// Capabilities describes what a target can prove after a send.
	Capabilities = intern.Capabilities
	// SendResult is the target's report after Send.
	SendResult = intern.SendResult
	// Readback is a post-delivery observation of target state.
	Readback = intern.Readback
	// Fake is the in-memory target used by tests and the offline demo.
	Fake = intern.Fake
	// Verifier confirms a delivered change by reading target state.
	Verifier = intern.Verifier
	// ContextVerifier confirms a delivered change with request context.
	ContextVerifier = intern.ContextVerifier
	// Undoer reverses a delivered change when the target supports undo.
	Undoer = intern.Undoer
	// ContextUndoer reverses a delivered change with request context.
	ContextUndoer = intern.ContextUndoer
	// ContextReader reads target state with request context.
	ContextReader = intern.ContextReader
	// ContextLookup looks up a send with request context.
	ContextLookup = intern.ContextLookup
	// ContextSender sends a change with request context.
	ContextSender = intern.ContextSender
)

// Bool returns a pointer to v for SendResult.Applied.
func Bool(v bool) *bool { return intern.Bool(v) }

// NewFake returns an in-memory target.
func NewFake() *Fake { return intern.NewFake() }
