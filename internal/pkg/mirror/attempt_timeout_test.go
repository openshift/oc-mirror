package mirror

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.podman.io/image/v5/copy"
	"go.podman.io/image/v5/signature"
	"go.podman.io/image/v5/types"

	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
)

func TestMirrorCopyRetriesWithFreshAttemptTimeout(t *testing.T) {
	global := &GlobalOptions{SecurePolicy: false}
	_, sharedOpts := SharedImageFlags()
	_, deprecatedTLSVerifyOpt := DeprecatedTLSVerifyFlags()
	_, srcOpts := ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := RetryFlags()
	retryOpts.MaxRetry = 1
	retryOpts.Delay = time.Millisecond

	opts := CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Destination:         "oci:test",
		Mode:                MirrorToDisk,
		MultiArch:           "all",
		Format:              "oci",
		AttemptTimeout:      25 * time.Millisecond,
	}

	mm := &mockMirrorCopyTimeoutOnce{}
	m := New(mm, &mockMirrorDelete{})
	err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/test", "oci:test", "copy", &opts)
	require.NoError(t, err)
	assert.Equal(t, 2, mm.attempts, "the copy should retry once with a fresh attempt context")
}

type mockMirrorCopyTimeoutOnce struct {
	attempts int
}

func (o *mockMirrorCopyTimeoutOnce) CopyImage(ctx context.Context, _ *signature.PolicyContext, _, _ types.ImageReference, _ *copy.Options) ([]byte, error) {
	o.attempts++
	if _, ok := ctx.Deadline(); !ok {
		return nil, fmt.Errorf("attempt context has no deadline")
	}
	if o.attempts == 1 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []byte("test"), nil
}
