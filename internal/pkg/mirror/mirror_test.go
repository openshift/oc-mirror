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
	"sync/atomic"
	"syscall"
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

// The delete path keeps the upstream containers/common allowlist as its
// retry classification, rather than oc-mirror's inverted classifier,
// because a retried delete is not idempotent: c/image resolves a tag
// reference to a digest on every call, so a retry after a successful
// manifest delete could delete a replacement manifest pushed under the
// tag. The subtests pin both directions against a 500-returning registry:
// the errcode shape, which upstream retries, is retried; the unparsed
// shape, which oc-mirror's inverted classifier would also retry, is not.
func TestDeleteRetryClassification(t *testing.T) {
	global := &GlobalOptions{SecurePolicy: false}
	_, sharedOpts := SharedImageFlags()
	_, deprecatedTLSVerifyOpt := DeprecatedTLSVerifyFlags()
	_, srcOpts := ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	dstFlags, destOpts := ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := RetryFlags()
	_ = dstFlags.Set("dest-tls-verify", "false")
	retryOpts.MaxRetry = 2
	retryOpts.Delay = 10 * time.Millisecond
	opts := CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Mode:                MirrorToDisk,
	}
	m := New(&mockMirrorCopy{}, &mockMirrorDelete{}).(*Mirror)

	runDelete := func(t *testing.T, handler http.HandlerFunc) (int32, error) {
		t.Helper()
		var attempts int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&attempts, 1)
			handler(w, r)
		}))
		defer s.Close()
		u, err := url.Parse(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		err = m.delete(context.Background(), consts.DockerProtocol+u.Host+"/test:tag", &opts)
		return atomic.LoadInt32(&attempts), err
	}

	t.Run("errcode server error is retried", func(t *testing.T) {
		attempts, err := runDelete(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			// code UNKNOWN maps to HTTP 500; upstream's classifier retries
			// every errcode except its four definitive ones.
			fmt.Fprint(w, `{"errors":[{"code":"UNKNOWN","message":"boom","detail":{}}]}`)
		})
		assert.Error(t, err)
		assert.Equal(t, int32(3), attempts,
			"upstream's classifier retries the errcode shape")
	})

	t.Run("unparsed server error is not retried", func(t *testing.T) {
		attempts, err := runDelete(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream exploded", http.StatusInternalServerError)
		})
		assert.Error(t, err)
		assert.Equal(t, int32(1), attempts,
			"the delete path must not use the inverted classifier")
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

	// The rejected-login case in this table asserts #1677's fail-fast
	// behavior, which now applies once the auth blip window has elapsed;
	// while the window is open the same error is retryable, as
	// TestAuthBlipWindow covers (#1706).
	firstAuthRejection.Store(time.Now().Add(-(authBlipWindow() + time.Second)).UnixNano())
	consecutiveCopyFailures.Store(0)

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
			err: fmt.Errorf("proxy: %w", &net.OpError{
				Op:  "proxyconnect",
				Err: &net.OpError{Op: "remote error", Err: errors.New("tls: internal error")},
			}),
			retryable: true,
		},
		{
			// #1677: the token endpoint rejected the credentials themselves.
			// Re-sending the same credentials cannot change the answer once
			// the auth blip window (#1706) has elapsed, which the preamble
			// of this test arranges.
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
			// Local filesystem failures are deterministic: an unreadable
			// path, a full disk or a read-only filesystem cannot be fixed by
			// resending the same request.
			name:      "permission denied is not retryable",
			err:       &fs.PathError{Op: "open", Path: "/workspace/oci-layout", Err: syscall.EACCES},
			retryable: false,
		},
		{
			name:      "disk full is not retryable",
			err:       fmt.Errorf("writing blob to file: %w", &fs.PathError{Op: "write", Path: "/workspace/layer.tar", Err: syscall.ENOSPC}),
			retryable: false,
		},
		{
			name:      "read-only filesystem is not retryable",
			err:       &fs.PathError{Op: "open", Path: "/mnt/ro/oci-layout", Err: syscall.EROFS},
			retryable: false,
		},
		{
			// Network-flavored errnos stay retryable, as under the previous
			// upstream classifier.
			name:      "connection refused is retryable",
			err:       fmt.Errorf("dial tcp 127.0.0.1:5000: %w", syscall.ECONNREFUSED),
			retryable: true,
		},
		{
			name:      "errcode TOOMANYREQUESTS is retryable",
			err:       errcode.Error{Code: errcode.ErrorCodeTooManyRequests, Message: "Rate exceeded"},
			retryable: true,
		},
		{
			// Registry error messages are server-controlled text: c/image
			// turns a 429 with a JSON details field into TOOMANYREQUESTS and
			// uses the details as the message. One quoting a deterministic
			// marker must not turn the retryable rate limit permanent; the
			// typed code decides, as under the previous upstream classifier.
			name: "errcode TOOMANYREQUESTS quoting a deterministic marker is retryable",
			err: errcode.Error{
				Code:    errcode.ErrorCodeTooManyRequests,
				Message: "rate limited: Deleting images not implemented",
			},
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
			// An expired or lost upload session fails with this code; a retry
			// starts a fresh session.
			name:      "errcode BLOB_UPLOAD_UNKNOWN is retryable",
			err:       errcode.Error{Code: errcodev2.ErrorCodeBlobUploadUnknown},
			retryable: true,
		},
		{
			// Upload failures that a fresh upload session can fix: Quay
			// expires sessions mid-upload and reports BLOB_UPLOAD_INVALID, and
			// a digest or size mismatch can come from a source stream that was
			// corrupted in transit. A transient BLOB_UPLOAD_INVALID succeeds
			// via an upload restart, so these must stay retryable.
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
			// Under --secure-policy, an image whose only signature fails
			// verification fails with the bare InvalidSignatureError
			// rather than the PolicyRequirementError wrapper that several
			// signatures produce; both rejections are deterministic.
			name:      "invalid signature verification is not retryable",
			err:       signature.InvalidSignatureError{},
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
			// The blob reader embeds the registry error of a failed
			// reconnect with %v (no error chain), so the trace is diagnostic
			// text of an enclosing level and never decides retryability; the
			// deepest cause, the broken read itself, does. A blob 404 during
			// a reconnect can be transient (registries with eventual
			// consistency), and a genuinely missing blob fails fast at the
			// manifest stage of the retry.
			name: "reconnect 404 embedded in an unexpected EOF is retryable",
			err: fmt.Errorf("%w (after reconnecting, fetching blob: %v)",
				io.ErrUnexpectedEOF, errors.New("StatusCode: 404, \"Not found\"")), //nolint:errorlint // the %v reproduces the chain-less embedding c/image uses
			retryable: true,
		},
		{
			// Multi-error wraps are invisible to errors.Unwrap; the walk
			// descends into the first element, the decisive error - the
			// shape oc-mirror's artifactfilter produces with errors.Join
			// of the copy error and the source Close error.
			name: "joined error is classified by its first element",
			err: errors.Join(
				fmt.Errorf("StatusCode: %d, %q", http.StatusNotFound, "Not Found"),
				errors.New("error closing source: file already closed")),
			retryable: false,
		},
		{
			// With source mirrors configured, c/image reports
			// "(Mirrors also failed: [mirror: %v]): primary: %w" - the
			// mirrors' errors are message text only, while the primary's
			// error stays typed in the chain. A mirror's 404 is the normal
			// state for a cold pull-through cache, so it must not turn the
			// primary's transient 500 into a permanent failure.
			name: "mirror 404 does not mask the primary's retryable 500",
			err: fmt.Errorf("initializing source docker://registry.redhat.io/example/image:latest: %w",
				fmt.Errorf("(Mirrors also failed: [%s]): %s: %w",
					"cache.company.local: StatusCode: 404, \"Not found\"",
					"registry.redhat.io/example/image:latest",
					docker.UnexpectedHTTPStatusError{StatusCode: http.StatusInternalServerError})),
			retryable: true,
		},
		{
			// The mirror fallback does not soften genuinely missing images:
			// the primary's typed errcode still fails fast.
			name: "mirror 404 does not mask the primary's manifest unknown",
			err: fmt.Errorf("initializing source docker://registry.redhat.io/example/image:latest: %w",
				fmt.Errorf("(Mirrors also failed: [%s]): %s: %w",
					"cache.company.local: StatusCode: 404, \"Not found\"",
					"registry.redhat.io/example/image:latest",
					errcode.Error{Code: errcodev2.ErrorCodeManifestUnknown, Message: "manifest unknown"})),
			retryable: false,
		},
		{
			// The masking direction that fails fast: the mirror failed
			// transiently (500) while the primary's unparsed response was a
			// definitive 404. The mirror-fallback wrapper is an enclosing
			// level whose quoted text never decides; the deepest cause is
			// the primary's own error, which leads with the 404 and fails
			// fast - a flaky mirror cannot turn a genuinely missing image
			// into retries spent on every image of a large set.
			name: "mirror 500 does not mask the primary's unparsed 404",
			err: fmt.Errorf("(Mirrors also failed: [%s]): %s: %w",
				`cache.company.local: StatusCode: 500, "Internal Server Error"`,
				"registry.redhat.io/example/image:latest",
				errors.New(`StatusCode: 404, "Not Found"`)),
			retryable: false,
		},
		{
			// c/image's fallback wrappers quote the failures of endpoints it
			// has already abandoned, so the quoted text must never decide the
			// classification. Here an HTTP mirror that is missing an insecure
			// setting fails with a scheme mismatch, the client falls back to
			// the primary, and the primary fails transiently; the scheme
			// mismatch sentinel is only text in this chain, not an error, so
			// the primary's retryable 500 decides.
			name: "mirror scheme mismatch does not mask the primary's retryable 500",
			err: fmt.Errorf("initializing source docker://registry.redhat.io/example/image:latest: %w",
				fmt.Errorf("(Mirrors also failed: [%s]): %s: %w",
					"http.company.local: Get \"https://http.company.local/v2/\": http: server gave HTTP response to HTTPS client",
					"registry.redhat.io/example/image:latest",
					docker.UnexpectedHTTPStatusError{StatusCode: http.StatusInternalServerError})),
			retryable: true,
		},
		{
			// Same conflation via the blob-read fallback path: the fallback
			// source's reconnect trace quotes a 404 while the decisive error
			// is the transient EOF from the broken primary read.
			name: "fallback source reconnect 404 does not mask the transient EOF",
			err: fmt.Errorf("reading blob: %w",
				fmt.Errorf("(Fallback sources also failed: [%s]): %w",
					"cache.company.local: unexpected EOF (after reconnecting, fetching blob: StatusCode: 404, \"Not found\")",
					io.ErrUnexpectedEOF)),
			retryable: true,
		},
		{
			// The primary failing with an unparsed 429 while the body quotes
			// status-like text: the real response status leads the c/image
			// messages, so it wins over anything quoted later in the body.
			name: "unparsed 429 with 403-like body text is retryable",
			err: fmt.Errorf("reading manifest in registry: %w",
				fmt.Errorf("StatusCode: %d, %q%.0w", http.StatusTooManyRequests, "rate limited, blame StatusCode: 403",
					errors.New("error parsing HTTP 429 response body: invalid character 'r' looking for beginning of value: \"rate limited, blame StatusCode: 403\""))),
			retryable: true,
		},
		{
			// Same conflation via the reconnect trace: a response body that
			// quotes a reconnect trace (e.g. a proxy echoing an upstream
			// fetch failure) must not override the response's own status.
			// The trace is body text, not a real reconnect of the blob
			// reader, so the retryable 429 decides.
			name: "unparsed 429 with a reconnect trace in the body is retryable",
			err: fmt.Errorf("reading manifest in registry: %w",
				fmt.Errorf("StatusCode: %d, %q%.0w", http.StatusTooManyRequests,
					"(after reconnecting, fetching blob: StatusCode: 404, \"Not found\")",
					errors.New("error parsing HTTP 429 response body: invalid character '(' looking for beginning of value: \"(after reconnecting, fetching blob: StatusCode: 404, \\\"Not found\\\"\""))),
			retryable: true,
		},
		{
			// Same conflation via the deterministic-message markers: a
			// response body quoting one of them (e.g. a registry echoing a
			// platform selection failure) must not override the response's
			// own status. A message carrying a response-status marker
			// describes that response, so anything else in it is quoted body
			// text, and the response's own status decides.
			name: "unparsed 429 with a platform-selection error in the body is retryable",
			err: fmt.Errorf("reading manifest in registry: %w",
				fmt.Errorf("StatusCode: %d, %q%.0w", http.StatusTooManyRequests,
					"no instances found for platform linux/amd64",
					errors.New("error parsing HTTP 429 response body: invalid character 'n' looking for beginning of value: \"no instances found for platform linux/amd64\""))),
			retryable: true,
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
			// The same selection, when a single-arch copy happens from a
			// manifest list or image index lacking the system
			// architecture: deterministic, the retry resubmits the same
			// platform filter.
			name:      "no matching system image in a manifest list is not retryable",
			err:       errors.New(`no image found in manifest list for architecture "amd64", variant "", OS "linux"`),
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
			// After a successful manifest delete, c/image's signature
			// cleanup fails deterministically when the lookaside is
			// configured without a staging location. Retrying re-runs the
			// delete against a manifest that is already gone, replacing the
			// operator-actionable error with a confusing missing-image one.
			name:      "lookaside signature cleanup without staging is not retryable",
			err:       errors.New("Writing directly to a https lookaside https://registry.example.com/repo@sha256:abcdef.sig is not supported. Configure a lookaside-staging: location"),
			retryable: false,
		},
		{
			// The same cleanup, for a signature URL scheme no lookaside
			// speaks: deterministic misconfiguration.
			name:      "unsupported signature scheme delete cleanup is not retryable",
			err:       errors.New("Unsupported scheme when deleting signature from ftp://registry.example.com/repo@sha256:abcdef.sig"),
			retryable: false,
		},
		{
			// The copy-path counterpart: a lookaside signature write for
			// a scheme it does not speak, surfacing after the manifest
			// has already been uploaded; retrying cannot fix the
			// registries.d configuration.
			name:      "unsupported signature write scheme is not retryable",
			err:       errors.New("Unsupported scheme when writing signature to ftp://registry.example.com/repo@sha256:abcdef.sig"),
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

// TestAuthBlipWindow covers #1706: an isolated mid-run token-endpoint
// rejection is retried within the blip window, while genuinely unusable
// credentials still fail fast once the window elapses without a successful
// copy to reset it (#1677).
func TestAuthBlipWindow(t *testing.T) {
	t.Cleanup(func() { firstAuthRejection.Store(0) })
	authErr := fmt.Errorf("trying to reuse blob: %w", docker.ErrUnauthorizedForCredentials{
		Err: errcode.Error{Code: errcode.ErrorCodeUnauthorized, Message: "Username not found"},
	})
	elapsed := time.Now().Add(-(authBlipWindow() + time.Second)).UnixNano()

	t.Run("fresh rejection opens the window and is retried", func(t *testing.T) {
		firstAuthRejection.Store(0)
		assert.True(t, IsErrorRetryable(authErr))
	})

	t.Run("rejection inside the window is retried", func(t *testing.T) {
		firstAuthRejection.Store(time.Now().Add(-authBlipWindow() / 2).UnixNano())
		assert.True(t, IsErrorRetryable(authErr))
	})

	t.Run("window elapsed fails fast", func(t *testing.T) {
		firstAuthRejection.Store(elapsed)
		assert.False(t, IsErrorRetryable(authErr))
	})

	t.Run("a successful copy resets the window", func(t *testing.T) {
		firstAuthRejection.Store(elapsed)
		noteCopyOutcome(nil)
		assert.True(t, IsErrorRetryable(authErr))
	})

	t.Run("a failed copy does not reset the window", func(t *testing.T) {
		firstAuthRejection.Store(elapsed)
		noteCopyOutcome(errors.New("copy failed"))
		assert.False(t, IsErrorRetryable(authErr))
	})

	t.Run("an explicit --retry-times sizes the window", func(t *testing.T) {
		t.Cleanup(func() { authBlipWindowNanos.Store(0) })
		// three retries span 2^3-1 seconds, plus the jitter headroom.
		configureAuthBlipWindow(3)
		assert.Equal(t, 7*time.Second*11/10, authBlipWindow())
		firstAuthRejection.Store(time.Now().Add(-8 * time.Second).UnixNano())
		assert.False(t, IsErrorRetryable(authErr))
		firstAuthRejection.Store(time.Now().Add(-5 * time.Second).UnixNano())
		assert.True(t, IsErrorRetryable(authErr))
		// absurd budgets clamp instead of overflowing.
		configureAuthBlipWindow(64)
		assert.Equal(t, maxAuthBlipWindow, authBlipWindow())
	})

	t.Run("retryOptionsFrom sizes the window only for explicit budgets", func(t *testing.T) {
		t.Cleanup(func() { authBlipWindowNanos.Store(0) })
		retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 12}})
		assert.Equal(t, defaultAuthBlipWindow, authBlipWindow())
		retryOptionsFrom(&CopyOptions{RetryOpts: &retry.Options{MaxRetry: 12}, RetryTimesExplicit: true})
		// the full exponential chain of 12 retries: 2^12-1 seconds plus
		// jitter headroom.
		assert.Equal(t, 4095*time.Second*11/10, authBlipWindow())
	})
}

// TestDegradedRunRescue covers #1707: during a degraded run (many
// consecutive failed copy attempts, nothing succeeding), verdict-derived
// permanent classifications become retryable, while errors that waiting
// cannot fix stay permanent.
func TestDegradedRunRescue(t *testing.T) {
	t.Cleanup(func() { consecutiveCopyFailures.Store(0) })
	rawForbidden := docker.UnexpectedHTTPStatusError{StatusCode: http.StatusForbidden}
	manifestUnknown := fmt.Errorf("reading manifest: %w",
		errcode.Error{Code: errcodev2.ErrorCodeManifestUnknown, Message: "manifest unknown"})

	t.Run("healthy run keeps verdict permanents fail-fast", func(t *testing.T) {
		consecutiveCopyFailures.Store(0)
		assert.False(t, IsErrorRetryable(rawForbidden))
		assert.False(t, IsErrorRetryable(manifestUnknown))
	})

	t.Run("degraded run retries verdict permanents", func(t *testing.T) {
		consecutiveCopyFailures.Store(maxHealthyRunFailures)
		assert.True(t, IsErrorRetryable(rawForbidden))
		assert.True(t, IsErrorRetryable(manifestUnknown))
	})

	t.Run("errors waiting cannot fix stay permanent while degraded", func(t *testing.T) {
		consecutiveCopyFailures.Store(maxHealthyRunFailures)
		assert.False(t, IsErrorRetryable(fmt.Errorf("pinging container registry: %w",
			&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}})))
		assert.False(t, IsErrorRetryable(fmt.Errorf("writing blob to file: %w",
			&fs.PathError{Op: "write", Path: "/workspace/layer.tar", Err: syscall.ENOSPC})))
		assert.False(t, IsErrorRetryable(fmt.Errorf("wrapped: %w", context.Canceled)))
	})

	t.Run("a success clears the degradation", func(t *testing.T) {
		consecutiveCopyFailures.Store(maxHealthyRunFailures)
		noteCopyOutcome(nil)
		assert.False(t, IsErrorRetryable(rawForbidden))
	})

	t.Run("failures accumulate into degradation", func(t *testing.T) {
		consecutiveCopyFailures.Store(0)
		for range maxHealthyRunFailures {
			noteCopyOutcome(errors.New("copy failed"))
		}
		assert.True(t, IsErrorRetryable(rawForbidden))
	})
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
