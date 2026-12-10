package claudecontrol

import "context"

type interruptWriteAdmissionKey struct{}

func WithInterruptWriteAdmission(ctx context.Context, admit func() error) context.Context {
	return context.WithValue(ctx, interruptWriteAdmissionKey{}, admit)
}

func InterruptWriteAdmission(ctx context.Context) func() error {
	admit, _ := ctx.Value(interruptWriteAdmissionKey{}).(func() error)
	return admit
}
