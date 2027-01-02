package obs

import "context"

// Series traces the rounds or turns of a loop, one span after another. The next
// span ends the one before, so a loop that leaves early needs only one End.
type Series struct{ span *Span }

// Next ends the running span and starts the next one from ctx.
func (s *Series) Next(ctx context.Context, name string, opts ...StartOption) context.Context {
	s.End()
	ctx, s.span = Start(ctx, name, opts...)
	return ctx
}

// Span is the running span. It is nil before the first round and after End.
func (s *Series) Span() *Span { return s.span }

// End ends the running span, if there is one.
func (s *Series) End() {
	s.span.End()
	s.span = nil
}
