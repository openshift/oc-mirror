package mirror

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsErrorRetryableUnexpectedEOF(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "bare", err: io.ErrUnexpectedEOF},
		{
			name: "blob reader reconnect",
			err: fmt.Errorf("writing blob: %w",
				fmt.Errorf("happened during read: %w",
					fmt.Errorf("%w (while reconnecting: %v)", io.ErrUnexpectedEOF, io.EOF))),
		},
		{
			name: "http transport",
			err: &url.Error{
				Op:  "Patch",
				URL: "http://127.0.0.1:55000/v2/odf4/odf-rhel9-operator/blobs/uploads/example",
				Err: &net.OpError{
					Op:  "readfrom",
					Net: "tcp",
					Err: fmt.Errorf("happened during read: %w",
						fmt.Errorf("%w (while reconnecting: %v)", io.ErrUnexpectedEOF, io.EOF)),
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.True(t, IsErrorRetryable(tt.err))
		})
	}
	assert.False(t, IsErrorRetryable(io.EOF), "a clean EOF is not a truncated stream")
}
