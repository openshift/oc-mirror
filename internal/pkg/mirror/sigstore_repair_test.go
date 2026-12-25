package mirror

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.podman.io/image/v5/copy"
	"go.podman.io/image/v5/signature"
	"go.podman.io/image/v5/types"

	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
)

func TestExpiredSigstoreTag(t *testing.T) {
	const tag = "sha256-58b1dc5427b699255a73475f5e96e9f658f49214e5bd56d03c534fa87980efb1.sig"
	// Quay's time-machine error, as returned while writing signatures for a
	// destination tag that has been deleted or expired.
	err := fmt.Errorf("writing signatures: reading manifest %s in central-quay-s3.example/ocp4/ubi8-minimal: unknown: Tag %s was deleted or has expired. To pull, revive via time machine", tag, tag)
	got, ok := expiredSigstoreTag(err)
	require.True(t, ok)
	assert.Equal(t, tag, got)
	assert.True(t, isExpiredSigstoreTagError(err))
	assert.False(t, IsErrorRetryable(err), "the default classifier must not spend the retry budget re-reading an expired tag")

	assert.False(t, isExpiredSigstoreTagError(fmt.Errorf("writing blob: %w", ioUnexpected())))
	_, ok = expiredSigstoreTag(fmt.Errorf("writing signatures: manifest unknown"))
	assert.False(t, ok)
}

func ioUnexpected() error { return context.DeadlineExceeded }

func TestMirrorCopyRepairsExpiredSigstoreTag(t *testing.T) {
	const (
		digest = "sha256:58b1dc5427b699255a73475f5e96e9f658f49214e5bd56d03c534fa87980efb1"
		tag    = "sha256-58b1dc5427b699255a73475f5e96e9f658f49214e5bd56d03c534fa87980efb1.sig"
	)
	src := consts.DockerProtocol + "registry.redhat.io/ubi8-minimal@" + digest
	dest := consts.DockerProtocol + "central-quay-s3.example/ocp4/ubi8-minimal"
	expired := fmt.Errorf("writing signatures: reading manifest %s in central-quay-s3.example/ocp4/ubi8-minimal: unknown: Tag %s was deleted or has expired. To pull, revive via time machine", tag, tag)

	mock := &sigstoreCopyMock{failImageWith: expired}
	opts := sigstoreTestOptions(t)
	opts.RetryOpts.MaxRetry = 5

	err := New(mock, &mockMirrorDelete{}).Run(context.Background(), src, dest, "copy", opts)
	require.NoError(t, err)
	require.Len(t, mock.copied, 3)
	assert.NotContains(t, mock.copied[0].src, ".sig")
	assert.Contains(t, mock.copied[1].src, tag)
	assert.Contains(t, mock.copied[1].dest, tag)
	assert.True(t, mock.copied[1].removeSignatures, "copying the .sig tag must not recurse into signature handling")
	assert.NotContains(t, mock.copied[2].src, ".sig")
}

func TestMirrorCopyDoesNotRetryFailedSigstoreRepair(t *testing.T) {
	const tag = "sha256-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.sig"
	src := consts.DockerProtocol + "registry.example/ns/repo:1.0"
	dest := consts.DockerProtocol + "mirror.example/ns/repo:1.0"
	expired := fmt.Errorf("writing signatures: copying signatures to %s:%s: unknown: Tag %s was deleted or has expired", dest, tag, tag)

	mock := &sigstoreCopyMock{failImageWith: expired, failSig: true}
	opts := sigstoreTestOptions(t)
	opts.RetryOpts.MaxRetry = 5

	err := New(mock, &mockMirrorDelete{}).Run(context.Background(), src, dest, "copy", opts)
	require.Error(t, err)
	assert.ErrorIs(t, err, errExpiredSignature)
	assert.Len(t, mock.copied, 2, "a failed repair is not retried by the default classifier")
}

func TestMirrorCopyRetriesFailedSigstoreRepairWhenRetryTimesExplicit(t *testing.T) {
	const tag = "sha256-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.sig"
	src := consts.DockerProtocol + "registry.example/ns/repo:1.0"
	dest := consts.DockerProtocol + "mirror.example/ns/repo:1.0"
	expired := fmt.Errorf("writing signatures: copying signatures to %s:%s: unknown: Tag %s was deleted or has expired", dest, tag, tag)

	mock := &sigstoreCopyMock{failImageWith: expired, failSig: true}
	opts := sigstoreTestOptions(t)
	opts.RetryOpts.MaxRetry = 5
	opts.RetryTimesExplicit = true

	err := New(mock, &mockMirrorDelete{}).Run(context.Background(), src, dest, "copy", opts)
	require.Error(t, err)
	assert.ErrorIs(t, err, errExpiredSignature)
	// explicit budget: 1 + MaxRetry outer attempts, each one image copy plus one repair
	assert.Len(t, mock.copied, 2*(1+opts.RetryOpts.MaxRetry), "an explicit --retry-times must retry a failed repair")
}

func sigstoreTestOptions(t *testing.T) *CopyOptions {
	t.Helper()
	global := &GlobalOptions{SecurePolicy: false, WorkingDir: t.TempDir()}
	_, sharedOpts := SharedImageFlags()
	_, deprecatedTLSVerifyOpt := DeprecatedTLSVerifyFlags()
	_, srcOpts := ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := RetryFlags()
	retryOpts.Delay = time.Millisecond
	return &CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Destination:         "oci:test",
		Mode:                MirrorToMirror,
		Function:            string(CopyMode),
	}
}

type sigstoreCall struct {
	src              string
	dest             string
	removeSignatures bool
}

type sigstoreCopyMock struct {
	copied        []sigstoreCall
	failImageWith error
	failSig       bool
	imageCalls    int
}

func (m *sigstoreCopyMock) CopyImage(_ context.Context, _ *signature.PolicyContext, destRef, srcRef types.ImageReference, opts *copy.Options) ([]byte, error) {
	call := sigstoreCall{
		src:              srcRef.StringWithinTransport(),
		dest:             destRef.StringWithinTransport(),
		removeSignatures: opts.RemoveSignatures,
	}
	m.copied = append(m.copied, call)
	if strings.Contains(call.src, ".sig") {
		if m.failSig {
			return nil, fmt.Errorf("signature blob upload failed")
		}
		return []byte("sig"), nil
	}
	m.imageCalls++
	if m.failSig || m.imageCalls == 1 {
		return nil, m.failImageWith
	}
	return []byte("ok"), nil
}
