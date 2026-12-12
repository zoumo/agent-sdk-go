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

var PendingEvents func(session any) int
