package mirror

import (
	"fmt"
	"testing"

	"github.com/docker/distribution/registry/api/errcode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.podman.io/common/pkg/retry"
	"go.podman.io/image/v5/docker"
)

func TestRetryOptionsFromUnauthorizedCap(t *testing.T) {
	blob401 := fmt.Errorf("writing blob: %w", errcode.Error{
		Code:    errcode.ErrorCodeUnauthorized,
		Message: "unauthorized: access to the requested resource is not authorized",
	})
	creds := docker.ErrUnauthorizedForCredentials{Err: errcode.Error{
		Code:    errcode.ErrorCodeUnauthorized,
		Message: "Username not found",
	}}

	ro := retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 5}})
	require.NotNil(t, ro.IsErrorRetryable)
	assert.Equal(t, 5, ro.MaxRetry)
	assert.True(t, ro.IsErrorRetryable(blob401))
	assert.True(t, ro.IsErrorRetryable(blob401))
	assert.False(t, ro.IsErrorRetryable(blob401), "the default path stops after two 401 retries")
	assert.False(t, ro.IsErrorRetryable(creds))
	assert.False(t, ro.IsErrorRetryable(fmt.Errorf("trying to reuse blob: %w", creds)))
	assert.False(t, ro.IsErrorRetryable(errcode.Error{Code: errcode.ErrorCodeDenied, Message: "denied"}))
	assert.True(t, ro.IsErrorRetryable(docker.UnexpectedHTTPStatusError{StatusCode: 500}))

	// A second image gets its own cap.
	other := retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 5}})
	assert.True(t, other.IsErrorRetryable(blob401))
}
