package web

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
)

// Reason says for the log why a connection failed. It leaves out the address,
// because the id of a cart can be in it.
func Reason(err error) error {
	for _, plain := range []error{context.Canceled, context.DeadlineExceeded, http.ErrSchemeMismatch, io.EOF, io.ErrUnexpectedEOF} {
		if errors.Is(err, plain) {
			return plain
		}
	}
	if e, ok := errors.AsType[syscall.Errno](err); ok {
		return e // like "connection refused"
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return errors.New("the name cannot be looked up")
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return errors.New("the certificate is not valid here")
	}
	return errors.New("the connection failed")
}
