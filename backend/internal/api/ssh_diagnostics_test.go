package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSSHFailureReason(t *testing.T) {
	denied := errors.New("ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain")
	for _, tc := range []struct {
		code  string
		err   error
		state authObservation
	}{
		{"key_rejected", denied, authObservation{method: "publickey", offered: true, attempted: true}},
		{"password_rejected", denied, authObservation{method: "password", offered: true, attempted: true}},
		{"key_unavailable", denied, authObservation{method: "publickey"}},
		{"password_unavailable", denied, authObservation{method: "password"}},
		{"additional_auth", denied, authObservation{method: "publickey", partial: true}},
		{"key_exchange", &ssh.AlgorithmNegotiationError{What: "key exchange", RequestedAlgorithms: []string{"PRIVATE_TEXT"}}, authObservation{}},
		{"host_key_algorithm", &ssh.AlgorithmNegotiationError{What: "host key"}, authObservation{}},
		{"signature_algorithm", errors.New("ssh: no common public key signature algorithm, PRIVATE_TEXT"), authObservation{}},
		{"dns", &net.DNSError{Err: "PRIVATE_TEXT"}, authObservation{}},
		{"disconnected", io.EOF, authObservation{method: "publickey", attempted: true}},
		{"disconnected", errors.New("ssh: disconnect, reason PRIVATE_TEXT"), authObservation{}},
		{"refused", syscall.ECONNREFUSED, authObservation{}},
		{"timeout", context.DeadlineExceeded, authObservation{}},
		{"handshake", errors.New("PRIVATE_TEXT"), authObservation{}},
	} {
		t.Run(tc.code, func(t *testing.T) {
			got := tc.state.failure(fmt.Errorf("ssh: handshake failed: %w", tc.err))
			if got.code != tc.code || strings.Contains(got.Error(), "PRIVATE_TEXT") {
				t.Fatalf("unexpected diagnostic %+v", got)
			}
		})
	}
}
