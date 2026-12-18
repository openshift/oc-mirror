package mirror

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"

	"github.com/docker/distribution/registry/api/errcode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.podman.io/common/pkg/retry"
	"go.podman.io/image/v5/docker"
)

func TestExplicitRetryTimesReplacesTheClassifier(t *testing.T) {
	http500 := docker.UnexpectedHTTPStatusError{StatusCode: http.StatusInternalServerError}
	creds := docker.ErrUnauthorizedForCredentials{Err: errcode.Error{
		Code:    errcode.ErrorCodeUnauthorized,
		Message: "Username not found",
	}}
	nxdomain := &net.DNSError{Err: "no such host", Name: "registry.example.com", IsNotFound: true}
	permanent := fmt.Errorf("manifest invalid")

	// No flag: budget 5, and the classifier still rejects errors it does not know.
	deflt := retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 5}})
	assert.Equal(t, 5, deflt.MaxRetry)
	assert.True(t, deflt.IsErrorRetryable(http500))
	assert.False(t, deflt.IsErrorRetryable(permanent))
	assert.False(t, deflt.IsErrorRetryable(fmt.Errorf("trying to reuse blob: %w", creds)))
	assert.False(t, deflt.IsErrorRetryable(nxdomain))

	// Raising the number without the explicit-flag marker does not override classification.
	raised := retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 20}})
	assert.Equal(t, 20, raised.MaxRetry)
	assert.False(t, raised.IsErrorRetryable(permanent))

	shared := &retry.Options{MaxRetry: 20}
	explicit := retryOptionsFrom(&CopyOptions{RetryOpts: shared, RetryAllErrors: true})
	require.NotNil(t, explicit.IsErrorRetryable)
	assert.NotSame(t, shared, explicit)
	assert.Nil(t, shared.IsErrorRetryable, "opts.RetryOpts is shared across images and must not be mutated")
	assert.Equal(t, 20, explicit.MaxRetry)
	assert.True(t, explicit.IsErrorRetryable(http500))
	assert.True(t, explicit.IsErrorRetryable(permanent))
	assert.True(t, explicit.IsErrorRetryable(fmt.Errorf("trying to reuse blob: %w", creds)))
	assert.True(t, explicit.IsErrorRetryable(nxdomain))
	assert.False(t, explicit.IsErrorRetryable(context.Canceled))
	assert.False(t, explicit.IsErrorRetryable(nil))
}
