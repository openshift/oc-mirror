package mirror

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/stretchr/testify/assert"
	"go.podman.io/image/v5/copy"
	"go.podman.io/image/v5/docker"
	"go.podman.io/image/v5/signature"
	"go.podman.io/image/v5/types"

	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
)

func TestMirrorCopy(t *testing.T) {
	testFolder := t.TempDir()
	testFile := testFolder + "/testDigest.txt"

	global := &GlobalOptions{SecurePolicy: false}

	_, sharedOpts := SharedImageFlags()
	_, deprecatedTLSVerifyOpt := DeprecatedTLSVerifyFlags()
	_, srcOpts := ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := RetryFlags()

	opts := CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Destination:         "oci:test",
		Dev:                 false,
		Mode:                MirrorToDisk,
		MultiArch:           "all",
		Format:              "oci",
		SignPassphraseFile:  "test-digest",
		DigestFile:          testFile,
	}

	mm := &mockMirrorCopy{}
	md := &mockMirrorDelete{}
	m := New(mm, md)

	t.Run("Testing Mirror : copy should pass", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/test", "oci:test", "copy", &opts)
		if err != nil {
			t.Fatal("should pass")
		}
	})

	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), "broken", "oci:test", "copy", &opts)
		assert.Equal(t, "invalid source name broken: Invalid image name \"broken\", expected colon-separated transport:reference", err.Error())
	})

	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/tes", "broken", "copy", &opts)
		assert.Equal(t, "invalid destination name broken: Invalid image name \"broken\", expected colon-separated transport:reference", err.Error())
	})

	opts.MultiArch = "other"
	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/tes", "oci:test", "copy", &opts)
		assert.Equal(t, "unknown multi-arch option \"other\". Choose one of the supported options: 'system', 'all', or 'index-only'", err.Error())
	})

	opts.All = true
	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/tes", "oci:test", "copy", &opts)
		assert.Equal(t, "cannot use --all and --multi-arch flags together", err.Error())
	})

	opts.All = true
	opts.MultiArch = ""
	opts.EncryptionKeys = []string{"test"}
	opts.DecryptionKeys = []string{"test"}
	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/tes", "oci:test", "copy", &opts)
		assert.Equal(t, "--encryption-key and --decryption-key cannot be specified together", err.Error())
	})

	opts.All = true
	opts.MultiArch = ""
	opts.EncryptionKeys = nil
	opts.DecryptionKeys = nil
	opts.SignPassphraseFile = "test"
	opts.SignByFingerprint = "test"
	opts.SignBySigstorePrivateKey = "test"
	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/tes", "oci:test", "copy", &opts)
		assert.Equal(t, "only one of --sign-by and sign-by-sigstore-private-key can be used with sign-passphrase-file", err.Error())
	})
}

func TestMirrorCheck(t *testing.T) {
	global := &GlobalOptions{SecurePolicy: false}

	_, sharedOpts := SharedImageFlags()
	_, deprecatedTLSVerifyOpt := DeprecatedTLSVerifyFlags()
	srcFlags, srcOpts := ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	dstFlags, destOpts := ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := RetryFlags()

	_ = srcFlags.Set("src-tls-verify", "false")
	_ = dstFlags.Set("dest-tls-verify", "false")
	opts := CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Destination:         "oci:test",
		Dev:                 false,
		Mode:                MirrorToDisk,
		MultiArch:           "all",
		Format:              "oci",
		SignPassphraseFile:  "test-digest",
	}

	mm := &mockMirrorCopy{}
	md := &mockMirrorDelete{}
	m := New(mm, md)

	// Set up a fake registry.
	s := httptest.NewServer(registry.New())
	defer s.Close()
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	imageAbsolutePath, err := filepath.Abs(consts.TestFolder + "albo-bundle-image")
	if err != nil {
		t.Fatal(err)
	}

	src := consts.DirProtocol + imageAbsolutePath
	dest := consts.DockerProtocol + u.Host + "/albo-test:latest"
	err = New(NewMirrorCopy(), NewMirrorDelete()).Run(context.Background(), src, dest, "copy", &opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("Testing Mirror : check should pass", func(t *testing.T) {
		_, err := m.Check(context.Background(), dest, &opts, false)
		if err != nil {
			t.Fatal("should pass")
		}
	})

	t.Run("Testing Mirror : check should pass", func(t *testing.T) {
		_, err := m.Check(context.Background(), "broken", &opts, false)
		assert.Equal(t, "invalid source name broken: Invalid image name \"broken\", expected colon-separated transport:reference", err.Error())
	})
}

// TestMirrorDelete
func TestMirrorDelete(t *testing.T) {
	global := &GlobalOptions{SecurePolicy: false}

	_, sharedOpts := SharedImageFlags()
	_, deprecatedTLSVerifyOpt := DeprecatedTLSVerifyFlags()
	srcFlags, srcOpts := ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	dstFlags, destOpts := ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := RetryFlags()

	_ = srcFlags.Set("src-tls-verify", "false")
	_ = dstFlags.Set("dest-tls-verify", "false")

	opts := CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Destination:         "oci:test",
		Dev:                 false,
		Mode:                MirrorToDisk,
		MultiArch:           "all",
		Format:              "oci",
		SignPassphraseFile:  "test-digest",
	}

	// Set up a fake registry.
	s := httptest.NewServer(registry.New())
	defer s.Close()
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	imageAbsolutePath, err := filepath.Abs(consts.TestFolder + "albo-bundle-image")
	if err != nil {
		t.Fatal(err)
	}

	src := consts.DirProtocol + imageAbsolutePath
	dest := consts.DockerProtocol + u.Host + "/albo-test:latest"
	err = New(NewMirrorCopy(), NewMirrorDelete()).Run(context.Background(), src, dest, "copy", &opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("Testing Mirror : delete should pass", func(t *testing.T) {
		err = New(NewMirrorCopy(), NewMirrorDelete()).Run(context.Background(), src, dest, "delete", &opts)
		if err != nil {
			t.Fatal("should not fail")
		}
	})

	t.Run("Testing Mirror : delete should fail", func(t *testing.T) {
		err = New(NewMirrorCopy(), NewMirrorDelete()).Run(context.Background(), src, "broken", "delete", &opts)
		assert.Equal(t, "invalid source name broken: Invalid image name \"broken\", expected colon-separated transport:reference", err.Error())
	})

	t.Run("Testing Mirror : delete should fail", func(t *testing.T) {
		err = New(NewMirrorCopy(), NewMirrorDelete()).Run(context.Background(), src, src, "delete", &opts)
		assert.Equal(t, "Deleting images not implemented for dir: images", err.Error())
	})
}

// TestMirrorParseMultiArch
func TestMirrorParseMultiArch(t *testing.T) {
	res, _ := parseMultiArch("system")
	assert.Equal(t, copy.ImageListSelection(0), res)

	res, _ = parseMultiArch("all")
	assert.Equal(t, copy.ImageListSelection(1), res)

	res, _ = parseMultiArch("index-only")
	assert.Equal(t, copy.ImageListSelection(2), res)

	_, err := parseMultiArch("other")
	assert.Equal(t, "unknown multi-arch option \"other\". Choose one of the supported options: 'system', 'all', or 'index-only'", err.Error())
}

func TestIsErrorRetryable(t *testing.T) {
	// wrapLikeSignatureUpload reproduces the error chain returned by
	// go.podman.io/image when a registry rejects a signature manifest upload.
	wrapLikeSignatureUpload := func(err error) error {
		return fmt.Errorf("copying image 3/4 from manifest list: writing signatures: %w",
			fmt.Errorf("uploading manifest sha256-0123.sig to example.com/ns/image: %w", err))
	}
	httpStatusError := func(statusCode int) error {
		return docker.UnexpectedHTTPStatusError{StatusCode: statusCode}
	}

	tests := []struct {
		name      string
		err       error
		retryable bool
	}{
		{
			name:      "nil error is not retryable",
			err:       nil,
			retryable: false,
		},
		{
			name:      "500 internal server error is retryable",
			err:       httpStatusError(http.StatusInternalServerError),
			retryable: true,
		},
		{
			name:      "501 not implemented is retryable",
			err:       httpStatusError(http.StatusNotImplemented),
			retryable: true,
		},
		{
			name:      "502 bad gateway is retryable",
			err:       httpStatusError(http.StatusBadGateway),
			retryable: true,
		},
		{
			name:      "503 service unavailable is retryable",
			err:       httpStatusError(http.StatusServiceUnavailable),
			retryable: true,
		},
		{
			name:      "504 gateway timeout is retryable",
			err:       httpStatusError(http.StatusGatewayTimeout),
			retryable: true,
		},
		{
			name:      "wrapped 500 internal server error is retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusInternalServerError)),
			retryable: true,
		},
		{
			name:      "wrapped 501 not implemented is retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusNotImplemented)),
			retryable: true,
		},
		{
			name:      "wrapped 502 bad gateway is retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusBadGateway)),
			retryable: true,
		},
		{
			name:      "wrapped 503 service unavailable is retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusServiceUnavailable)),
			retryable: true,
		},
		{
			name:      "wrapped 504 gateway timeout is retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusGatewayTimeout)),
			retryable: true,
		},
		{
			name:      "400 bad request is not retryable",
			err:       httpStatusError(http.StatusBadRequest),
			retryable: false,
		},
		{
			name:      "401 unauthorized is not retryable",
			err:       httpStatusError(http.StatusUnauthorized),
			retryable: false,
		},
		{
			name:      "404 not found is not retryable",
			err:       httpStatusError(http.StatusNotFound),
			retryable: false,
		},
		{
			name:      "505 http version not supported is not retryable",
			err:       httpStatusError(http.StatusHTTPVersionNotSupported),
			retryable: false,
		},
		{
			name:      "wrapped 404 not found is not retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusNotFound)),
			retryable: false,
		},
		{
			name:      "wrapped 505 http version not supported is not retryable",
			err:       wrapLikeSignatureUpload(httpStatusError(http.StatusHTTPVersionNotSupported)),
			retryable: false,
		},
		{
			name:      "context deadline exceeded is retryable",
			err:       context.DeadlineExceeded,
			retryable: true,
		},
		{
			name:      "wrapped context deadline exceeded is retryable",
			err:       fmt.Errorf("copying image: %w", context.DeadlineExceeded),
			retryable: true,
		},
		{
			name:      "context canceled is not retryable",
			err:       context.Canceled,
			retryable: false,
		},
		{
			name:      "wrapped context canceled is not retryable",
			err:       fmt.Errorf("copying image: %w", context.Canceled),
			retryable: false,
		},
		{
			// The remaining cases are delegated to go.podman.io/common/pkg/retry.
			name:      "connection refused is retryable",
			err:       syscall.ECONNREFUSED,
			retryable: true,
		},
		{
			name:      "network operation error with connection reset is retryable",
			err:       &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNRESET},
			retryable: true,
		},
		{
			name:      "wrapped connection refused is retryable",
			err:       fmt.Errorf("pinging container registry: %w", syscall.ECONNREFUSED),
			retryable: true,
		},
		{
			name:      "unrelated error is not retryable",
			err:       errors.New("unrelated error"),
			retryable: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.retryable, isErrorRetryable(tt.err))
		})
	}
}

type (
	mockMirrorCopy   struct{}
	mockMirrorDelete struct{}
)

func (o *mockMirrorCopy) CopyImage(ctx context.Context, pc *signature.PolicyContext, destRef, srcRef types.ImageReference, opts *copy.Options) ([]byte, error) {
	return []byte("test"), nil
}

func (o *mockMirrorDelete) DeleteImage(ctx context.Context, dest string, opts *CopyOptions) error {
	return nil
}
