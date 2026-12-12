package codexbridge

import (
	"context"
	"io"
)

type Transport struct {
	Reader io.ReadCloser
	Writer io.WriteCloser
	Stderr io.ReadCloser
	Wait   func(context.Context) error
}

var NewClient, NewCore any

type RecoveryKey struct{}

var (
	PendingEvents func(session any) (beforeResume, pending int)
	Discard       func(context.Context, any) error
)
