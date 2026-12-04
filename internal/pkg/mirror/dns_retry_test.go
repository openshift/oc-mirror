package mirror

import (
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsErrorRetryableTransientDNS(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		retryable bool
	}{
		{
			name:      "SERVFAIL",
			err:       &net.DNSError{Err: "server misbehaving", Name: "registry.redhat.io", Server: "192.168.125.21:53", IsTemporary: true},
			retryable: true,
		},
		{
			name:      "DNS timeout",
			err:       &net.DNSError{Err: "i/o timeout", Name: "cdn01.quay.io", IsTimeout: true},
			retryable: true,
		},
		{
			name: "wrapped SERVFAIL",
			err: fmt.Errorf("reading signatures: %w", &net.OpError{
				Op:  "dial",
				Net: "tcp",
				Err: &net.DNSError{Err: "server misbehaving", Name: "cdn01.quay.io", IsTemporary: true},
			}),
			retryable: true,
		},
		{
			name:      "NXDOMAIN",
			err:       &net.DNSError{Err: "no such host", Name: "registry.example.com", IsNotFound: true},
			retryable: false,
		},
		{
			name:      "DNS error without temporary flag",
			err:       &net.DNSError{Err: "server misbehaving", Name: "registry.example.com"},
			retryable: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.retryable, IsErrorRetryable(tt.err))
		})
	}
}
