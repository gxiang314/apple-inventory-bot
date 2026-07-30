package webhook_test

import (
	"errors"
	"sync/atomic"
)

// exploderReader fails on the first read and records that it happened. It is how
// "the secret is checked before the body is touched" becomes observable: if the
// handler reads the body of a request it should have rejected, read flips.
type exploderReader struct {
	read atomic.Bool
}

func (e *exploderReader) Read([]byte) (int, error) {
	e.read.Store(true)
	return 0, errors.New("the body must not be read before the secret is validated")
}
