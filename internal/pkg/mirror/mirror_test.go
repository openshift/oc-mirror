package mirror

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/docker/distribution/registry/api/errcode"
	errcodev2 "github.com/docker/distribution/registry/api/v2"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.podman.io/common/pkg/retry"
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
		assert.Contains(t, err.Error(), "unknown multi-arch option")
	})

	opts.All = true
	t.Run("Testing Mirror : copy should fail", func(t *testing.T) {
		err := m.Run(context.Background(), consts.DockerProtocol+"localhost.localdomain:5000/tes", "oci:test", "copy", &opts)
		assert.Equal(t, "MultiArch and All options cannot be used together", err.Error())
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
	res, platforms, err := parseMultiArch("system")
	assert.NoError(t, err)
	assert.Equal(t, copy.ImageListSelection(0), res)
	assert.Nil(t, platforms)

	res, platforms, err = parseMultiArch("all")
	assert.NoError(t, err)
	assert.Equal(t, copy.ImageListSelection(1), res)
	assert.Nil(t, platforms)

	res, platforms, err = parseMultiArch("index-only")
	assert.NoError(t, err)
	assert.Equal(t, copy.ImageListSelection(2), res)
	assert.Nil(t, platforms)

	// Platform strings are no longer handled by parseMultiArch — they go through
	// determinePlatformSelection via InstancePlatforms. Any unknown string is an error.
	_, _, err = parseMultiArch("linux/amd64,linux/arm64")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown multi-arch option")

	_, _, err = parseMultiArch("other")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown multi-arch option")
}

func TestDeterminePlatformSelection(t *testing.T) {
	t.Run("Priority 1: valid InstancePlatforms returns CopySpecificImages", func(t *testing.T) {
		opts := &CopyOptions{InstancePlatforms: []string{"linux/amd64", "linux/arm64"}}
		sel, platforms, err := determinePlatformSelection(opts)
		assert.NoError(t, err)
		assert.Equal(t, copy.CopySpecificImages, sel)
		assert.Equal(t, []copy.InstancePlatformFilter{
			{OS: "linux", Architecture: "amd64"},
			{OS: "linux", Architecture: "arm64"},
		}, platforms)
	})

	t.Run("Priority 1: invalid platform string returns error", func(t *testing.T) {
		opts := &CopyOptions{InstancePlatforms: []string{"invalid"}}
		_, _, err := determinePlatformSelection(opts)
		assert.Error(t, err)
	})

	t.Run("Priority 2: MultiArch=all returns CopyAllImages", func(t *testing.T) {
		opts := &CopyOptions{MultiArch: "all"}
		sel, platforms, err := determinePlatformSelection(opts)
		assert.NoError(t, err)
		assert.Equal(t, copy.CopyAllImages, sel)
		assert.Nil(t, platforms)
	})

	t.Run("Priority 2: MultiArch=system returns CopySystemImage", func(t *testing.T) {
		opts := &CopyOptions{MultiArch: "system"}
		sel, platforms, err := determinePlatformSelection(opts)
		assert.NoError(t, err)
		assert.Equal(t, copy.CopySystemImage, sel)
		assert.Nil(t, platforms)
	})

	t.Run("Priority 2: All=true returns CopyAllImages", func(t *testing.T) {
		opts := &CopyOptions{All: true}
		sel, platforms, err := determinePlatformSelection(opts)
		assert.NoError(t, err)
		assert.Equal(t, copy.CopyAllImages, sel)
		assert.Nil(t, platforms)
	})

	t.Run("Priority 2: MultiArch and All together return error", func(t *testing.T) {
		opts := &CopyOptions{MultiArch: "all", All: true}
		_, _, err := determinePlatformSelection(opts)
		assert.Error(t, err)
	})

	t.Run("empty options returns CopySystemImage", func(t *testing.T) {
		opts := &CopyOptions{}
		sel, platforms, err := determinePlatformSelection(opts)
		assert.NoError(t, err)
		assert.Equal(t, copy.CopySystemImage, sel)
		assert.Nil(t, platforms)
	})
}

func TestIsErrorRetryable(t *testing.T) {
	tooManyRequests := docker.UnexpectedHTTPStatusError{StatusCode: http.StatusTooManyRequests}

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
			// The inversion itself: an error nobody has catalogued yet is
			// retried instead of silently bypassing --retry-times.
			name:      "unknown error is retryable",
			err:       errors.New("some never-seen-before transient failure"),
			retryable: true,
		},
		{
			name:      "429 too many requests is retryable",
			err:       tooManyRequests,
			retryable: true,
		},
		{
			name:      "wrapped 429 too many requests is retryable",
			err:       fmt.Errorf("wrapped: %w", tooManyRequests),
			retryable: true,
		},
		{
			name:      "408 request timeout is retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusRequestTimeout},
			retryable: true,
		},
		{
			// #1679: registries (notably Quay) return 401 transiently on blob
			// uploads (authorization readiness, permission propagation). Bad
			// credentials are excluded separately via
			// docker.ErrUnauthorizedForCredentials.
			name:      "401 unauthorized is retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusUnauthorized},
			retryable: true,
		},
		{
			name:      "500 internal server error is retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusInternalServerError},
			retryable: true,
		},
		{
			name:      "502 bad gateway is retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusBadGateway},
			retryable: true,
		},
		{
			name:      "504 gateway timeout is retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusGatewayTimeout},
			retryable: true,
		},
		{
			// All 5xx are treated alike: they are server-side conditions, and
			// enumerating "which 5xx are transient" is the allowlist game this
			// classifier no longer plays.
			name:      "505 http version not supported is retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusHTTPVersionNotSupported},
			retryable: true,
		},
		{
			name:      "400 bad request is not retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusBadRequest},
			retryable: false,
		},
		{
			name:      "403 forbidden is not retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusForbidden},
			retryable: false,
		},
		{
			name:      "404 not found is not retryable",
			err:       docker.UnexpectedHTTPStatusError{StatusCode: http.StatusNotFound},
			retryable: false,
		},
		{
			name:      "context deadline exceeded is retryable",
			err:       context.DeadlineExceeded,
			retryable: true,
		},
		{
			name:      "context canceled is not retryable",
			err:       context.Canceled,
			retryable: false,
		},
		{
			name:      "bare ErrTooManyRequests sentinel is retryable",
			err:       docker.ErrTooManyRequests,
			retryable: true,
		},
		{
			name:      "wrapped ErrTooManyRequests sentinel is retryable",
			err:       fmt.Errorf("wrapped: %w", docker.ErrTooManyRequests),
			retryable: true,
		},
		{
			// #1672 / PR #1454: dropped CDN connections surface as
			// io.ErrUnexpectedEOF from the blob reader.
			name:      "io.ErrUnexpectedEOF is retryable",
			err:       fmt.Errorf("reading blob: %w", io.ErrUnexpectedEOF),
			retryable: true,
		},
		{
			// OCPBUGS-100297 / PR #1556: registries drop idle upload
			// connections; net/http reports it via this unexported sentinel.
			name:      "server closed idle connection is retryable",
			err:       errors.New("http: server closed idle connection"),
			retryable: true,
		},
		{
			name: "wrapped server closed idle connection is retryable",
			err: fmt.Errorf("writing blob: Patch %q: %w",
				"https://registry.example/v2/repo/blobs/uploads/abc",
				errors.New("http: server closed idle connection")),
			retryable: true,
		},
		{
			// #1681: transient DNS failures (SERVFAIL, timeouts, NXDOMAIN).
			name: "DNS server misbehaving is retryable",
			err: fmt.Errorf("pinging container registry: Get %q: %w",
				"https://registry.redhat.io/v2/",
				&url.Error{Op: "Get", URL: "https://registry.redhat.io/v2/", Err: &net.OpError{
					Op:  "dial",
					Net: "tcp",
					Err: &net.DNSError{Err: "server misbehaving", Name: "registry.redhat.io", Server: "192.168.125.21:53"},
				}}),
			retryable: true,
		},
		{
			// PR #1454: crypto/tls reports a TLS alert on a plain (non-QUIC)
			// connection as a *net.OpError{Op: "remote error"/"local error"}
			// wrapping the unexported tls.alert type, not as an exported
			// tls.AlertError.
			name:      "a TLS alert is retryable",
			err:       fmt.Errorf("read: %w", &net.OpError{Op: "remote error", Err: errors.New("tls: internal error")}),
			retryable: true,
		},
		{
			// Proxy connections may wrap the TLS alert in another net.OpError
			// with a different Op (e.g., "proxyconnect").
			name: "a nested TLS alert is retryable",
			err: fmt.Errorf("proxy: %w", &net.OpError{Op: "proxyconnect",
				Err: &net.OpError{Op: "remote error", Err: errors.New("tls: internal error")}}),
			retryable: true,
		},
		{
			// #1677: the token endpoint rejected the credentials themselves.
			// Re-sending the same credentials cannot change the answer.
			name: "invalid registry credentials are not retryable",
			err: fmt.Errorf("trying to reuse blob: %w", docker.ErrUnauthorizedForCredentials{
				Err: errcode.Error{Code: errcode.ErrorCodeUnauthorized, Message: "Username not found"},
			}),
			retryable: false,
		},
		{
			// #1679: the token was obtained, but the blob-upload endpoint
			// returned a transient 401 errcode.
			name: "blob-upload errcode UNAUTHORIZED is retryable",
			err: fmt.Errorf("writing blob: initiating layer upload to /v2/repo/blobs/uploads/ in registry: %w",
				errcode.Error{Code: errcode.ErrorCodeUnauthorized, Message: "access to the requested resource is not authorized"}),
			retryable: true,
		},
		{
			// Cert verification failures are deterministic misconfiguration;
			// retrying would burn the budget on every image of a large set.
			name:      "certificate verification failure is not retryable",
			err:       fmt.Errorf("pinging container registry: %w", &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}),
			retryable: false,
		},
		{
			// A missing local file (dir:/oci: layouts, archives) is permanent.
			name:      "fs.ErrNotExist is not retryable",
			err:       fmt.Errorf("opening oci layout: %w", fs.ErrNotExist),
			retryable: false,
		},
		{
			name:      "errcode TOOMANYREQUESTS is retryable",
			err:       errcode.Error{Code: errcode.ErrorCodeTooManyRequests, Message: "Rate exceeded"},
			retryable: true,
		},
		{
			// 403: valid token, operation not allowed (errcode DENIED).
			// Upstream also refuses to retry it.
			name:      "errcode DENIED is not retryable",
			err:       errcode.Error{Code: errcode.ErrorCodeDenied, Message: "requested access to the resource is denied"},
			retryable: false,
		},
		{
			// 405: the registry does not support the operation.
			name:      "errcode UNSUPPORTED is not retryable",
			err:       errcode.Error{Code: errcode.ErrorCodeUnsupported, Message: "The operation is unsupported."},
			retryable: false,
		},
		{
			// 500: errcode UNKNOWN stays retryable, preserving the treatment
			// of registry.redhat.io's "unknown: Not Found" responses.
			name:      "errcode UNKNOWN is retryable",
			err:       errcode.Error{Code: errcode.ErrorCodeUnknown, Message: "Not Found"},
			retryable: true,
		},
		{
			// Registries with eventual consistency (Quay) report unknown
			// blobs transiently; these were retryable under the previous
			// upstream classifier too.
			name:      "errcode BLOB_UNKNOWN is retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeBlobUnknown},
			retryable: true,
		},
		{
			name:      "errcode MANIFEST_BLOB_UNKNOWN is retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeManifestBlobUnknown},
			retryable: true,
		},
		{
			// Upload failures that a fresh upload session can fix: Quay
			// expires sessions mid-upload and reports BLOB_UPLOAD_INVALID, and
			// a digest or size mismatch can come from a source stream that was
			// corrupted in transit. The reviewer verified end to end that a
			// transient BLOB_UPLOAD_INVALID succeeds on main via an upload
			// restart and must stay retryable.
			name:      "errcode BLOB_UPLOAD_INVALID is retryable",
			err:       fmt.Errorf("writing blob: %w", errcode.Error{Code: errcodev2.ErrorCodeBlobUploadInvalid}),
			retryable: true,
		},
		{
			name:      "errcode DIGEST_INVALID is retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeDigestInvalid},
			retryable: true,
		},
		{
			name:      "errcode SIZE_INVALID is retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeSizeInvalid},
			retryable: true,
		},
		{
			// The trust policy rejection is deterministic configuration: every
			// retry evaluates the same policy against the same image.
			name:      "policy rejection is not retryable",
			err:       fmt.Errorf("Source image rejected: %w", signature.PolicyRequirementError("Refusing to run an image without a signature or pull-spec")),
			retryable: false,
		},
		{
			// The destination rejected the manifest itself. The type
			// deliberately has no Unwrap, so the registry's underlying
			// MANIFEST_INVALID code is invisible; either way, a retry
			// resubmits an identical manifest.
			name:      "manifest type rejection is not retryable",
			err:       fmt.Errorf("writing manifest: %w", types.ManifestTypeRejectedError{Err: errcode.Error{Code: errcodev2.ErrorCodeManifestInvalid, Message: "manifest invalid"}}),
			retryable: false,
		},
		{
			// HTTPS request to a plain-HTTP registry: --src-tls-verify=false
			// (or the dest variant) is missing. Deterministic.
			name: "scheme mismatch is not retryable",
			err: fmt.Errorf("pinging container registry %s: %w", "localhost:5000",
				&url.Error{Op: "Get", URL: "https://localhost:5000/v2/", Err: http.ErrSchemeMismatch}),
			retryable: false,
		},
		{
			// CodeRabbit PR review: the blob reader embeds the registry error
			// of a failed reconnect with %v (no error chain), so the status
			// must be recognized mid-message.
			name: "reconnect 404 embedded in an unexpected EOF is not retryable",
			err: fmt.Errorf("%w (after reconnecting, fetching blob: %v)",
				io.ErrUnexpectedEOF, errors.New("StatusCode: 404, \"Not found\"")),
			retryable: false,
		},
		{
			name:      "errcode MANIFESTUNKNOWN is not retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeManifestUnknown},
			retryable: false,
		},
		{
			// errcode.Errors.UnmarshalJSON collapses an error to the bare
			// errcode.ErrorCode whenever the registry echoes the code's
			// default message, so this is the shape most registries actually
			// produce for a missing manifest. Verified end to end against a
			// registry returning {"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}.
			name:      "bare errcode MANIFESTUNKNOWN code is not retryable",
			err:       fmt.Errorf("reading manifest latest in registry.example/repo: %w", errcodev2.ErrorCodeManifestUnknown),
			retryable: false,
		},
		{
			name:      "bare errcode DENIED code is not retryable",
			err:       fmt.Errorf("writing blob: %w", errcode.ErrorCodeDenied),
			retryable: false,
		},
		{
			// The default-message form of a transient 401 (#1679) must stay
			// retryable in the bare-code shape too.
			name:      "bare errcode UNAUTHORIZED code is retryable",
			err:       fmt.Errorf("writing blob: initiating layer upload: %w", errcode.ErrorCodeUnauthorized),
			retryable: true,
		},
		{
			name:      "errcode NAMEUNKNOWN is not retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeNameUnknown},
			retryable: false,
		},
		{
			// #1680: Quay TAG_EXPIRED reads back as a manifest-unknown shape
			// on the destination .sig tag and fails fast rather than burning
			// the retry budget; repairing the tag is a separate concern.
			name:      "wrapped errcode MANIFESTUNKNOWN is not retryable",
			err:       fmt.Errorf("writing signatures: %w", errcode.Error{Code: errcodev2.ErrorCodeManifestUnknown, Message: "Tag sha256-deadbeef.sig was deleted or has expired"}),
			retryable: false,
		},
		{
			// Deterministic: the source manifest list lacks the requested
			// OS/arch. oc-mirror's operand fallback (internal/pkg/batch)
			// detects the same message to strip the platform and recopy, so
			// the copy itself must fail fast.
			name:      "no instances found for platform is not retryable",
			err:       fmt.Errorf("copying image 1/2 from manifest list: %w", errors.New("no instances found for platform linux/amd64")),
			retryable: false,
		},
		{
			// c/image's delete error for a missing manifest (HTTP 404),
			// reported as a plain error.
			name:      "delete of a missing image is not retryable",
			err:       errors.New("Unable to delete quay.example/repo:tag. Image may not exist or is not stored with a v2 Schema in a v2 registry"),
			retryable: false,
		},
		{
			// Transports without deletion support cannot gain it by retrying.
			name:      "deleting not implemented for transport is not retryable",
			err:       errors.New("Deleting images not implemented for dir: images"),
			retryable: false,
		},
		{
			// A 404 whose body could not be parsed as an errcode payload:
			// c/image rewraps its unexported *unexpectedHTTPResponseError as
			// 'StatusCode: %d, %q' while keeping it in the chain, so the
			// message of the wrapped cause must be matched too.
			name: "unparsed HTTP 404 response body is not retryable",
			err: fmt.Errorf("reading manifest in registry: %w",
				fmt.Errorf("StatusCode: %d, %q%.0w", http.StatusNotFound, "Not found",
					errors.New("error parsing HTTP 404 response body: invalid character 'N' looking for beginning of value: \"Not found\""))),
			retryable: false,
		},
		{
			// An unparsed 403, as returned by reverse proxies and WAFs in
			// front of a registry (HTML/plain-text body). The status is only
			// recoverable from the "StatusCode: %d, %q" rewrap.
			name: "unparsed HTTP 403 response body is not retryable",
			err: fmt.Errorf("writing blob: initiating layer upload in registry: %w",
				fmt.Errorf("StatusCode: %d, %q%.0w", http.StatusForbidden, "<html>403 Forbidden</html>",
					errors.New("error parsing HTTP 403 response body: invalid character '<' looking for beginning of value: \"<html>403 Forbidden</html>\""))),
			retryable: false,
		},
		{
			// The raw unparsed-body shape without the rewrap must be matched
			// as well, via its own message.
			name:      "raw unparsed HTTP 403 response body is not retryable",
			err:       errors.New("error parsing HTTP 403 response body: invalid character '<' looking for beginning of value: \"<html>403 Forbidden</html>\""),
			retryable: false,
		},
		{
			// An unparsed 401 stays retryable, consistent with the parsed
			// 401 treatment (#1679): transient authorization blips.
			name: "unparsed HTTP 401 response body is retryable",
			err: fmt.Errorf("writing blob: initiating layer upload in registry: %w",
				fmt.Errorf("StatusCode: %d, %q%.0w", http.StatusUnauthorized, "unauthorized",
					errors.New("error parsing HTTP 401 response body: invalid character 'u' looking for beginning of value: \"unauthorized\""))),
			retryable: true,
		},
		{
			// Wrapped control-flow errors must stay permanent.
			name:      "wrapped context canceled is not retryable",
			err:       fmt.Errorf("Get %q: %w", "https://registry.example/v2/", context.Canceled),
			retryable: false,
		},
		{
			name:      "wrapped 403 forbidden is not retryable",
			err:       fmt.Errorf("Requesting bearer token: %w", docker.UnexpectedHTTPStatusError{StatusCode: http.StatusForbidden}),
			retryable: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.retryable, IsErrorRetryable(tt.err))
		})
	}
}

func TestRetryOptionsFrom(t *testing.T) {
	t.Run("nil RetryOpts yields usable options rather than a nil dereference", func(t *testing.T) {
		ro := retryOptionsFrom(&CopyOptions{})
		require.NotNil(t, ro)
		assert.NotNil(t, ro.IsErrorRetryable)
		assert.Equal(t, 0, ro.MaxRetry)
	})

	t.Run("caller options are copied, not mutated", func(t *testing.T) {
		shared := &retry.Options{MaxRetry: 5, Delay: 2 * time.Second}
		ro := retryOptionsFrom(&CopyOptions{RetryOpts: shared})
		require.NotNil(t, ro)
		assert.NotSame(t, shared, ro)
		assert.Equal(t, 5, ro.MaxRetry)
		assert.Equal(t, 2*time.Second, ro.Delay)
		assert.NotNil(t, ro.IsErrorRetryable)
		assert.Nil(t, shared.IsErrorRetryable, "opts.RetryOpts is shared across images and must not be mutated")
	})

	t.Run("installed classifier retries a 429", func(t *testing.T) {
		ro := retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 5}})
		require.NotNil(t, ro.IsErrorRetryable)
		assert.True(t, ro.IsErrorRetryable(docker.UnexpectedHTTPStatusError{StatusCode: http.StatusTooManyRequests}))
		assert.True(t, ro.IsErrorRetryable(docker.ErrTooManyRequests))
	})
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
