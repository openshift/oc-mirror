package mirror

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/distribution/reference"
	"github.com/docker/distribution/registry/api/errcode"
	errcodev2 "github.com/docker/distribution/registry/api/v2"
	"go.podman.io/common/pkg/retry"
	"go.podman.io/image/v5/copy"
	"go.podman.io/image/v5/docker"
	"go.podman.io/image/v5/manifest"
	"go.podman.io/image/v5/pkg/cli"
	"go.podman.io/image/v5/signature"
	"go.podman.io/image/v5/transports/alltransports"
	"go.podman.io/image/v5/types"

	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
	"github.com/openshift/oc-mirror/v2/internal/pkg/artifactfilter"
	"github.com/openshift/oc-mirror/v2/internal/pkg/registriesd"
)

type Mode string

// MirrorInterface  used to mirror images with container/images (skopeo)
type MirrorInterface interface {
	Run(ctx context.Context, src, dest string, mode Mode, opts *CopyOptions) (retErr error)
	Check(ctx context.Context, image string, opts *CopyOptions, asCopySrc bool) (bool, error)
}

type MirrorCopyInterface interface {
	CopyImage(ctx context.Context, pc *signature.PolicyContext, destRef, srcRef types.ImageReference, opts *copy.Options) ([]byte, error)
}

type MirrorDeleteInterface interface {
	DeleteImage(ctx context.Context, image string, opts *CopyOptions) error
}

// Mirror
type Mirror struct {
	mc   MirrorCopyInterface
	md   MirrorDeleteInterface
	Mode string
}

type MirrorCopy struct{}
type MirrorDelete struct{}

// New returns new Mirror instance
func New(mc MirrorCopyInterface, md MirrorDeleteInterface) MirrorInterface {
	return &Mirror{mc: mc, md: md}
}

func NewMirrorCopy() MirrorCopyInterface {
	return &MirrorCopy{}
}

func NewMirrorDelete() MirrorDeleteInterface {
	return &MirrorDelete{}
}

// Run - method to copy images from source to destination
func (o *Mirror) Run(ctx context.Context, src, dest string, mode Mode, opts *CopyOptions) (retErr error) {
	if mode == DeleteMode {
		return o.delete(ctx, dest, opts)
	}
	return o.copy(ctx, src, dest, opts)
}

func (o *MirrorCopy) CopyImage(ctx context.Context, pc *signature.PolicyContext, destRef, srcRef types.ImageReference, co *copy.Options) ([]byte, error) {
	return copy.Image(ctx, pc, destRef, srcRef, co)
}

func (o *MirrorDelete) DeleteImage(ctx context.Context, image string, co *CopyOptions) error {
	return nil
}

// copy - copy images setup and execute
func (o *Mirror) copy(ctx context.Context, src, dest string, opts *CopyOptions) (retErr error) {
	if err := ReexecIfNecessaryForImages([]string{src, dest}...); err != nil {
		return err
	}

	policyContext, err := opts.Global.GetPolicyContext(Mode(o.Mode))
	if err != nil {
		return fmt.Errorf("error loading trust policy: %v", err)
	}
	defer func() {
		if err := policyContext.Destroy(); err != nil {
			retErr = NoteCloseFailure(retErr, "tearing down policy context", err)
		}
	}()

	srcRef, err := alltransports.ParseImageName(src)
	if err != nil {
		return fmt.Errorf("invalid source name %s: %v", src, err)
	}
	destRef, err := alltransports.ParseImageName(dest)
	if err != nil {
		return fmt.Errorf("invalid destination name %s: %v", dest, err)
	}

	sourceCtx, err := opts.SrcImage.NewSystemContext()
	if err != nil {
		return err
	}
	if strings.Contains(src, opts.LocalStorageFQDN) { // when copying from cache, use HTTP
		sourceCtx.DockerInsecureSkipTLSVerify = types.OptionalBoolTrue
	}

	if !opts.RemoveSignatures {
		sourceCtx.RegistriesDirPath = registriesd.GetWorkingDirRegistrydConfigPath(opts.SrcImage.global.WorkingDir)
	}

	destinationCtx, err := opts.DestImage.NewSystemContext()
	if err != nil {
		return err
	}

	if strings.Contains(dest, opts.LocalStorageFQDN) { // when copying to cache, use HTTP
		destinationCtx.DockerInsecureSkipTLSVerify = types.OptionalBoolTrue
	}

	if !opts.RemoveSignatures {
		destinationCtx.RegistriesDirPath = registriesd.GetWorkingDirRegistrydConfigPath(opts.DestImage.global.WorkingDir)
	}

	var manifestType string
	if len(opts.Format) > 0 {
		manifestType, err = ParseManifestFormat(opts.Format)
		if err != nil {
			return err
		}
	}

	imageListSelection, instancePlatforms, err := determinePlatformSelection(opts)
	if err != nil {
		return err
	}

	if len(opts.EncryptionKeys) > 0 && len(opts.DecryptionKeys) > 0 {
		return fmt.Errorf("--encryption-key and --decryption-key cannot be specified together")
	}

	// c/image/copy.Image does allow creating both simple signing and sigstore signatures simultaneously,
	// with independent passphrases, but that would make the CLI probably too confusing.
	// For now, use the passphrase with either, but only one of them.
	if opts.SignPassphraseFile != "" && opts.SignByFingerprint != "" && opts.SignBySigstorePrivateKey != "" {
		return fmt.Errorf("only one of --sign-by and sign-by-sigstore-private-key can be used with sign-passphrase-file")
	}
	var passphrase string
	if opts.SignPassphraseFile != "" {
		p, err := cli.ReadPassphraseFile(opts.SignPassphraseFile)
		if err != nil {
			return err
		}
		passphrase = p
	}

	// opts.signByFingerprint triggers a GPG-agent passphrase prompt, possibly using a more secure channel,
	// so we usually shouldn’t prompt ourselves if no passphrase was explicitly provided.
	var signIdentity reference.Named = nil
	if opts.SignIdentity != "" {
		signIdentity, err = reference.ParseNamed(opts.SignIdentity)
		if err != nil {
			return fmt.Errorf("could not parse --sign-identity: %v", err)
		}
	}

	// hard coded ReportWriter to io.Discard
	co := &copy.Options{
		RemoveSignatures:                 opts.RemoveSignatures,
		SignBy:                           opts.SignByFingerprint,
		SignPassphrase:                   passphrase,
		SignBySigstorePrivateKeyFile:     opts.SignBySigstorePrivateKey,
		SignSigstorePrivateKeyPassphrase: []byte(passphrase),
		SignIdentity:                     signIdentity,
		ReportWriter:                     io.Discard,
		SourceCtx:                        sourceCtx,
		DestinationCtx:                   destinationCtx,
		ForceManifestMIMEType:            manifestType,
		ImageListSelection:               imageListSelection,
		InstancePlatforms:                instancePlatforms,
		PreserveDigests:                  opts.PreserveDigests,
		MaxParallelDownloads:             opts.ParallelLayerImages,
	}

	if opts.Global.LogLevel == "debug" {
		co.ReportWriter = opts.Stdout
	}

	if opts.RemoveOciArtifacts != "" {
		srcRef, err = artifactfilter.PrepareCopy(ctx, srcRef, co)
		if err != nil {
			return err
		}
	}

	//nolint:wrapcheck // context will be added by the calling function
	return retry.IfNecessary(ctx, func() error {
		manifestBytes, err := o.mc.CopyImage(ctx, policyContext, destRef, srcRef, co)
		if err != nil {
			return err
		}
		if opts.DigestFile != "" {
			manifestDigest, err := manifest.Digest(manifestBytes)
			if err != nil {
				return err
			}
			if err = os.WriteFile(opts.DigestFile, []byte(manifestDigest.String()), 0644); err != nil {
				return fmt.Errorf("failed to write digest to file %q: %w", opts.DigestFile, err)
			}
		}
		return nil
	}, retryOptionsFrom(opts))
}

// retryOptionsFrom returns a copy of the caller's retry options with oc-mirror's
// error classification installed. The copy matters: opts.RetryOpts is shared
// across all images and must not be mutated.
func retryOptionsFrom(opts *CopyOptions) *retry.Options {
	var ro retry.Options
	if opts.RetryOpts != nil {
		ro = *opts.RetryOpts
	}
	ro.IsErrorRetryable = IsErrorRetryable
	return &ro
}

// IsErrorRetryable reports whether err is worth retrying.
//
// It inverts the classification used by `go.podman.io/common/pkg/retry.IsErrorRetryable`:
// instead of only retrying errors that are known to be transient, oc-mirror retries
// every error except the few that are known to be permanent. The upstream allowlist
// keeps getting bypassed by transient failure modes observed in the field (unexpected
// EOF #1672, HTTP 500 #1673, deadline exceeded #1674, blob-upload 401 #1679, DNS
// failures #1681), each requiring another switch case or another upstream bump;
// transient failures come in more shapes than any allowlist can enumerate, while
// permanent failures come in only a few well-known shapes.
//
// A misclassified error is still bounded by --retry-times, so the cost of a wrong
// guess is a few delayed attempts, never a wrong result.
//
// The name intentionally mirrors the imported upstream function; the package
// qualifier keeps the two distinct, so there is no conflict.
func IsErrorRetryable(err error) bool {
	var (
		httpError            docker.UnexpectedHTTPStatusError
		authError            docker.ErrUnauthorizedForCredentials
		errCoder             errcode.ErrorCoder
		certVerifyError      *tls.CertificateVerificationError
		manifestTypeRejected types.ManifestTypeRejectedError
		policyRejected       signature.PolicyRequirementError
	)
	switch {
	case err == nil:
		return false
	case errors.Is(err, context.Canceled):
		// The run was interrupted; retrying would only fight the cancellation.
		// The retry loop itself also returns as soon as the context is done.
		return false
	case errors.As(err, &authError):
		// The token endpoint rejected the credentials themselves
		// ("unable to retrieve auth token: invalid username/password", #1677).
		// Resending identical credentials cannot change that answer.
		return false
	case errors.As(err, &certVerifyError):
		// Certificate verification failures (unknown CA, self-signed
		// certificate, hostname mismatch) are deterministic misconfiguration:
		// retrying cannot fix them, and burning the retry budget on every
		// image of a large imageset only delays the inevitable error.
		return false
	case errors.As(err, &manifestTypeRejected):
		// The destination registry rejected the manifest itself. The type
		// deliberately has no Unwrap, so the registry's underlying error code
		// is not visible here, but the rejection is deterministic all the
		// same: a retry resubmits the same manifest with the same conversion
		// options, and c/image has already performed the manifest-type
		// conversion it can do internally.
		return false
	case errors.As(err, &policyRejected):
		// The trust policy (--secure-policy) rejected the image or its
		// signatures. Deterministic configuration: every retry would evaluate
		// the same policy against the same image and reject it identically.
		return false
	case errors.As(err, &errCoder) && isPermanentErrorCode(errCoder.ErrorCode()):
		// Registry API errors carry the HTTP status of their code, so the
		// same status rule applies: DENIED (403), UNSUPPORTED (405) or
		// MANIFEST_UNKNOWN/NAME_UNKNOWN (404) are permanent, while
		// UNAUTHORIZED (401, transient blob-upload 401s, #1679),
		// TOOMANYREQUESTS (429) and UNKNOWN (500) are retried.
		//
		// ErrorCoder matches both shapes c/image surfaces: full
		// errcode.Error structs (registry supplied a custom message) and
		// bare errcode.ErrorCode values. errcode.Errors.UnmarshalJSON
		// collapses an error to the bare code whenever the registry echoes
		// the code's default message, which is the common case, so matching
		// only the struct shape (as the previous upstream classifier and
		// errcode's own JSON marshaling suggest) misses most real errors.
		return false
	case errors.As(err, &httpError) && isPermanentClientStatus(httpError.StatusCode):
		// Definitive 4xx client errors (400, 403, 404, 405, ...) are the
		// server refusing the request, not a transient condition. Registries
		// report most 4xx as errcode values (handled above); this shape comes
		// from unparsed statuses such as external blob fetches.
		return false
	case errors.Is(err, fs.ErrNotExist):
		// A missing file or directory (dir:/oci: layouts, archives) is permanent.
		return false
	case isPermanentMessage(err):
		// Permanent conditions reported as plain errors rather than typed
		// values; see isPermanentMessage.
		return false
	default:
		// Everything else is retried: 5xx server errors, rate limiting (429),
		// transient 401/408, unexpected EOF, TLS alerts, idle-connection
		// resets, DNS failures, and exhausted deadlines.
		return true
	}
}

// isPermanentClientStatus reports whether an HTTP 4xx status is a definitive
// client error that retrying cannot fix. 401, 408 and 429 are excluded because
// registries return them transiently (Quay blob-upload authorization blips
// #1679, request timeouts, rate limiting).
func isPermanentClientStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusUnauthorized, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return statusCode >= http.StatusBadRequest && statusCode < http.StatusInternalServerError
}

// isPermanentErrorCode applies the HTTP status rule of isPermanentClientStatus
// to a registry errcode. The blob-upload codes are excepted: a failed upload
// can succeed when the whole copy is retried with a fresh upload session and a
// re-read of the source (Quay expires upload sessions and reports
// BLOB_UPLOAD_INVALID, registries with eventual consistency report unknown
// blobs and uploads while a just-pushed object becomes visible, and a digest
// or size mismatch can come from a source stream corrupted in transit). They
// were retryable under the previous upstream classifier as well.
func isPermanentErrorCode(code errcode.ErrorCode) bool {
	switch code {
	case errcodev2.ErrorCodeBlobUnknown, errcodev2.ErrorCodeBlobUploadUnknown, errcodev2.ErrorCodeManifestBlobUnknown,
		errcodev2.ErrorCodeBlobUploadInvalid, errcodev2.ErrorCodeDigestInvalid, errcodev2.ErrorCodeSizeInvalid:
		return false
	}
	return isPermanentClientStatus(code.Descriptor().HTTPStatusCode)
}

// isPermanentMessage matches permanent conditions that the libraries involved
// report as plain errors instead of typed or sentinel values. They are matched
// by (stable) message because their types are unexported or plain fmt.Errorf:
//
//   - "no instances found for platform": the source manifest list lacks a
//     requested OS/arch. Deterministic, and oc-mirror's operand fallback in
//     internal/pkg/batch detects it by the same message to strip the platform
//     and recopy; an identical retry cannot add the missing platform.
//   - "Image may not exist or is not stored with a v2 Schema": c/image's
//     delete error for a missing manifest (HTTP 404).
//   - "Deleting images not implemented": the transport does not support
//     deletion at all.
//   - "http: server gave HTTP response to HTTPS client": an HTTPS request was
//     made to a plain-HTTP registry, i.e. --src-tls-verify=false (or the dest
//     variant) is missing. Deterministic; matched by message because some
//     c/image layers drop http.ErrSchemeMismatch from the error chain.
//   - c/image's messages for 4xx responses whose body could not be parsed as
//     an errcode payload: the "StatusCode: %d, %q" rewrap produced by
//     registryHTTPResponseToError and the "error parsing HTTP %d response
//     body" message of the unexported *docker.unexpectedHTTPResponseError it
//     wraps. Reverse proxies and WAFs return such bodies for 403 and other
//     denials. The embedded status gets the same rule as parsed statuses, so
//     401, 408, 429 and 5xx stay retryable.
func isPermanentMessage(err error) bool {
	for err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "no instances found for platform"),
			strings.Contains(msg, "Image may not exist or is not stored with a v2 Schema"),
			strings.Contains(msg, "Deleting images not implemented"),
			strings.Contains(msg, "http: server gave HTTP response to HTTPS client"):
			return true
		}
		if status, ok := messageHTTPStatus(msg); ok && isPermanentClientStatus(status) {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

// messageHTTPStatus extracts an HTTP status embedded in c/image's messages for
// responses whose body could not be parsed as an errcode payload: the
// "StatusCode: %d, %q" rewrap produced by registryHTTPResponseToError and the
// "error parsing HTTP %d response body" message of the unexported
// *docker.unexpectedHTTPResponseError it wraps. The markers are searched
// anywhere in the message, not only as a prefix: c/image's blob reader embeds
// the registry error of a failed reconnect with %v (no error chain), e.g.
// "unexpected EOF (after reconnecting, fetching blob: StatusCode: 404, ...)".
// The second result reports whether the message carries a status at all.
func messageHTTPStatus(msg string) (statusCode int, ok bool) {
	for _, marker := range []string{"StatusCode: ", "error parsing HTTP "} {
		rest := msg
		for {
			i := strings.Index(rest, marker)
			if i < 0 {
				break
			}
			rest = rest[i+len(marker):]
			end := 0
			for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
				end++
			}
			if end > 0 {
				if status, err := strconv.Atoi(rest[:end]); err == nil && status >= 100 && status <= 599 {
					return status, true
				}
			}
		}
	}
	return 0, false
}

// check exists - checks if image exists
func (o *Mirror) Check(ctx context.Context, image string, opts *CopyOptions, asCopySrc bool) (bool, error) {

	if err := ReexecIfNecessaryForImages([]string{image}...); err != nil {
		return false, err
	}

	imageRef, err := alltransports.ParseImageName(image)
	if err != nil {
		return false, fmt.Errorf("invalid source name %s: %v", image, err)
	}
	var sysCtx *types.SystemContext
	if asCopySrc {
		sysCtx, err = opts.SrcImage.NewSystemContext()
		if err != nil {
			return false, err
		}
	} else {
		sysCtx, err = opts.DestImage.NewSystemContext()
		if err != nil {
			return false, err
		}
	}

	ctx, cancel := opts.Global.CommandTimeoutContext()
	defer cancel()

	err = retry.IfNecessary(ctx, func() error {
		_, err := imageRef.NewImageSource(ctx, sysCtx)
		if err != nil {
			return err
		}
		return nil
	}, retryOptionsFrom(opts))

	if err == nil {
		return true, nil
	} else if strings.Contains(err.Error(), "manifest unknown") {
		return false, nil
	} else {
		return false, err
	}
}

// delete - delete images
func (o *Mirror) delete(ctx context.Context, image string, opts *CopyOptions) error {

	if err := ReexecIfNecessaryForImages([]string{image}...); err != nil {
		return err
	}

	imageRef, err := alltransports.ParseImageName(image)
	if err != nil {
		return fmt.Errorf("invalid source name %s: %v", image, err)
	}

	sysCtx, err := opts.DestImage.NewSystemContext()
	if err != nil {
		return err
	}

	if strings.Contains(image, opts.LocalStorageFQDN) { // when copying to cache, use HTTP
		sysCtx.DockerInsecureSkipTLSVerify = types.OptionalBoolTrue
	}

	return retry.IfNecessary(ctx, func() error {
		err := imageRef.DeleteImage(ctx, sysCtx)
		if err != nil {
			return err
		}
		return nil
	}, retryOptionsFrom(opts))
}

// determinePlatformSelection determines the image list selection and platform filters
// based on the provided copy options. It prioritizes InstancePlatforms (from ImageSetConfig)
// over the MultiArch flag.
func determinePlatformSelection(opts *CopyOptions) (copy.ImageListSelection, []copy.InstancePlatformFilter, error) {
	// Priority 1: Use InstancePlatforms if provided (set by batch worker from ImageSetConfig)
	if len(opts.InstancePlatforms) > 0 {
		platforms := make([]copy.InstancePlatformFilter, 0, len(opts.InstancePlatforms))
		for _, s := range opts.InstancePlatforms {
			p, err := v2alpha1.ParseInstancePlatformFilter(s)
			if err != nil {
				return copy.CopySystemImage, nil, err
			}
			platforms = append(platforms, copy.InstancePlatformFilter{OS: p.OS, Architecture: p.Architecture})
		}
		return copy.CopySpecificImages, platforms, nil
	}

	// Priority 2: Fall back to MultiArch flag (for CLI direct usage or default "all")
	if len(opts.MultiArch) > 0 && opts.All {
		return copy.CopySystemImage, nil, fmt.Errorf("MultiArch and All options cannot be used together")
	}

	imageListSelection := copy.CopySystemImage
	var instancePlatforms []copy.InstancePlatformFilter
	var err error

	if len(opts.MultiArch) > 0 {
		imageListSelection, instancePlatforms, err = parseMultiArch(opts.MultiArch)
		if err != nil {
			return copy.CopySystemImage, nil, err
		}
	}

	if opts.All {
		imageListSelection = copy.CopyAllImages
	}

	return imageListSelection, instancePlatforms, nil
}

// parseMultiArch parses legacy multi-arch option strings and returns the corresponding
// image list selection. Supports 'system', 'all', and 'index-only'.
// Platform filter strings (e.g. "linux/amd64") are handled by determinePlatformSelection.
func parseMultiArch(multiArch string) (copy.ImageListSelection, []copy.InstancePlatformFilter, error) {
	switch multiArch {
	case "system":
		return copy.CopySystemImage, nil, nil
	case "all":
		return copy.CopyAllImages, nil, nil
	// There is no CopyNoImages value in copy.ImageListSelection, but because we
	// don't provide an option to select a set of images to copy, we can use
	// CopySpecificImages.
	case "index-only":
		return copy.CopySpecificImages, nil, nil
	default:
		return copy.CopySystemImage, nil, fmt.Errorf("unknown multi-arch option %q. Choose one of the supported options: 'system', 'all', 'index-only', or a comma-separated platform list like 'linux/amd64,linux/arm64'", multiArch)
	}
}
