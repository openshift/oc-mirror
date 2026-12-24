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
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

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
		err := func() error {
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
		}()
		noteCopyOutcome(err)
		return err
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
	if opts.RetryTimesExplicit {
		// An explicit --retry-times is the operator's authority on how
		// long retrying may take: size the auth blip window to the full
		// span of that chain (see configureAuthBlipWindow).
		configureAuthBlipWindow(ro.MaxRetry)
	}
	return &ro
}

type retryDecision uint8

const (
	unknown retryDecision = iota
	retryable
	permanent
)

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
func IsErrorRetryable(err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, context.Canceled):
		// The run was interrupted; retrying would only fight the cancellation.
		// The retry loop itself also returns as soon as the context is done.
		return false
	case isAuthRejection(err):
		// The token endpoint rejected the credentials themselves
		// ("unable to retrieve auth token: invalid username/password",
		// #1677). Resending identical credentials cannot change that
		// answer when they are genuinely wrong - but the field shows
		// token endpoints rejecting valid credentials transiently,
		// mid-run (#1706). Admit the error while the run is inside the
		// blip window opened by the first rejection since the last
		// successful copy: an isolated blip recovers, while unusable
		// credentials see the window elapse without a reset and
		// #1677's fail-fast returns.
		return authRejectionWithinBlipWindow()
	case isDeterministicRejection(err):
		// Typed errors reporting that the request or its configuration
		// deterministically cannot succeed
		return false
	case isLocalDiskError(err):
		// Deterministic local filesystem conditions
		return false
	}

	if decision := classifyRegistryError(err); decision != unknown {
		if decision == permanent && isRunDegraded() {
			// #1707: while the run is degraded (no copy succeeded for
			// maxHealthyRunFailures consecutive attempts), a registry
			// verdict cannot be told apart from a registry outage, and
			// fail-fast would kill every image of a multi-day run within
			// minutes. The image gets its own bounded retry budget
			// instead: it recovers when the registry does, and a registry
			// that stays down still fails every subsequent image, so the
			// run ends.
			return true
		}
		return decision == retryable
	}

	decision := classifyMessage(err)
	if decision == permanent {
		// #1707: the same rescue for message-level verdicts.
		return isRunDegraded()
	}
	return true
}

func classifyRegistryError(err error) retryDecision {
	var (
		coder   errcode.ErrorCoder
		httpErr docker.UnexpectedHTTPStatusError
	)

	switch {
	case errors.As(err, &coder):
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
		//
		// The typed code decides terminally, in either direction: registry
		// error messages are server-controlled text (c/image uses a 429's
		// details field as the errcode message), so the message checks must
		// not override it. The previous upstream classifier decided typed
		// codes terminally as well.
		if isPermanentErrorCode(coder.ErrorCode()) {
			return permanent
		}
		return retryable
	case errors.As(err, &httpErr):
		// Raw unexpected statuses come from responses whose body could not
		// be parsed as an errcode payload, such as external blob fetches;
		// registries report most 4xx as errcode values (handled above).
		return classifyHTTPStatus(httpErr.StatusCode)
	case errors.Is(err, docker.ErrTooManyRequests):
		// c/image's token endpoints report a 429 with this sentinel.
		return retryable
	default:
		return unknown
	}
}

func classifyHTTPStatus(status int) retryDecision {
	switch status {
	case http.StatusUnauthorized, http.StatusRequestTimeout, http.StatusTooManyRequests:
		// 401, 408 and 429 are excluded because registries return them
		// transiently (Quay blob-upload authorization blips #1679, request
		// timeouts, rate limiting).
		return retryable
	}
	if status >= http.StatusBadRequest && status < http.StatusInternalServerError {
		return permanent
	}

	return retryable
}

// classifyMessage classifies the message of err's deepest cause. Enclosing
// wrappers only repeat the wrapped text as diagnostics, so their messages
// never decide retryability: a source mirror's 404, a response body quoting
// status-like text, and a blob reader's reconnect trace are all diagnostic
// text of enclosing levels. The deepest cause carries every decision the
// participating libraries report through messages. The walk descends both
// single wraps (errors.Unwrap) and multi-error wraps - errors.Join, or
// fmt.Errorf with several %w verbs as built by c/image's multierr and
// oc-mirror's artifactfilter - taking the first element of a multi-error
// as the decisive one, the same convention c/image uses when collapsing
// errcode.Errors.
func classifyMessage(err error) retryDecision {
	for {
		if cause := errors.Unwrap(err); cause != nil {
			err = cause
			continue
		}
		// errors.Unwrap returns nil for multi-error wraps; their first
		// element is the decisive error, later elements are cleanup
		// failures.
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			if errs := joined.Unwrap(); len(errs) > 0 && errs[0] != nil {
				err = errs[0]
				continue
			}
		}
		break
	}

	msg := err.Error()

	if status, ok := leadingHTTPStatus(msg); ok {
		return classifyHTTPStatus(status)
	}

	if isDeterministicMessage(msg) {
		return permanent
	}

	return unknown
}

// isDeterministicRejection reports whether err is one of the typed errors
// with which the participating libraries report that the request or its
// configuration deterministically cannot succeed. Resending an identical
// request evaluates the same checks and fails identically. Rejected-login
// errors are deliberately absent: they get the blip-window budget of
// IsErrorRetryable (#1706) instead of a terminal rejection.
func isDeterministicRejection(err error) bool {
	var (
		certVerifyError      *tls.CertificateVerificationError
		manifestTypeRejected types.ManifestTypeRejectedError
		policyRejected       signature.PolicyRequirementError
		invalidSignature     signature.InvalidSignatureError
	)
	switch {
	case errors.As(err, &certVerifyError):
		// Certificate verification failures (unknown CA, self-signed
		// certificate, hostname mismatch) are deterministic misconfiguration:
		// retrying cannot fix them, and burning the retry budget on every
		// image of a large imageset only delays the inevitable error.
		return true
	case errors.Is(err, http.ErrSchemeMismatch):
		// An HTTPS request was answered by a plain-HTTP server: the
		// --src-tls-verify=false (or dest variant) flag is missing.
		// Deterministic misconfiguration. The stdlib sentinel survives
		// c/image's %w wrapping, so no message matching is needed.
		return true
	case errors.As(err, &manifestTypeRejected):
		// The destination registry rejected the manifest itself. The type
		// deliberately has no Unwrap, so the registry's underlying error code
		// is not visible here, but the rejection is deterministic all the
		// same: a retry resubmits the same manifest with the same conversion
		// options, and c/image has already performed the manifest-type
		// conversion it can do internally.
		return true
	case errors.As(err, &policyRejected), errors.As(err, &invalidSignature):
		// The trust policy (--secure-policy) rejected the image or its
		// signatures. An image with several signatures fails with the
		// PolicyRequirementError wrapper, but one with exactly a single
		// signature fails with the bare InvalidSignatureError (unknown
		// signing key, failed verification); both rejections are
		// deterministic, every retry would evaluate the same policy
		// against the same signature and reject it identically.
		return true
	default:
		return false
	}
}

// isAuthRejection reports whether err is the typed error with which c/image
// reports that the token endpoint rejected the credentials themselves
// ("unable to retrieve auth token: invalid username/password").
func isAuthRejection(err error) bool {
	var authError docker.ErrUnauthorizedForCredentials
	return errors.As(err, &authError)
}

// The auth blip window bounds how long a rejected-login error stays
// retryable, counted from the first one observed since the last successful
// image copy. A token service that is briefly broken (restart,
// identity-backend cache miss) recovers inside the window, and the affected
// images retry through it; genuinely unusable credentials produce no
// successful copy to reset the window, and rejections stop being retried
// once it elapses - restoring #1677's fail-fast.
//
// With an explicit --retry-times, the window is sized to the full span of
// that retry chain instead: retry.IfNecessary's exponential backoff spends
// MaxRetry retries over 2^MaxRetry-1 seconds (up to ten percent more under
// jitter), and a window shorter than that would end the very retry chains
// the operator asked for before their last attempt - while a longer one
// would outlive the patience the flag expresses. The operator's number is
// the authority; the default below applies only to unconfigured budgets.
// Deriving the window from the budget also keeps the answer a wall-clock
// one, which is what the question ("blip or broken credentials?") is
// measured in: a count of retry events would map to wildly different
// runtimes because the backoff delays grow exponentially.
const (
	defaultAuthBlipWindow = 10 * time.Minute
	maxAuthBlipWindow     = 24 * time.Hour
)

var authBlipWindowNanos atomic.Int64

// authBlipWindow returns the configured blip window.
func authBlipWindow() time.Duration {
	if d := authBlipWindowNanos.Load(); d > 0 {
		return time.Duration(d)
	}
	return defaultAuthBlipWindow
}

// configureAuthBlipWindow sizes the blip window to the full span of
// maxRetry exponential retries plus jitter headroom, clamped to a day.
// retryOptionsFrom calls it only for an explicit --retry-times budget;
// anything else leaves the default window in place.
func configureAuthBlipWindow(maxRetry int) {
	if maxRetry <= 0 {
		return
	}
	window := maxAuthBlipWindow
	// 2^20 seconds already exceeds the clamp; stop before shift overflow.
	if maxRetry < 20 {
		window = (time.Duration(1)<<uint(maxRetry) - 1) * time.Second * 11 / 10
		if window > maxAuthBlipWindow {
			window = maxAuthBlipWindow
		}
	}
	authBlipWindowNanos.Store(int64(window))
}

// firstAuthRejection holds the unix-nanosecond time of the first
// rejected-login error since the last successful image copy (0: none).
var firstAuthRejection atomic.Int64

// authRejectionWithinBlipWindow records one rejected-login error and reports
// whether the run is still inside the blip window.
func authRejectionWithinBlipWindow() bool {
	now := time.Now()
	prev := firstAuthRejection.Load()
	if prev == 0 {
		// First rejection since the last success: open the window.
		firstAuthRejection.CompareAndSwap(0, now.UnixNano())
		return true
	}
	return now.Sub(time.Unix(0, prev)) <= authBlipWindow()
}

// noteCopyOutcome records the result of one image-copy attempt for the
// run-scoped retry budgets. A success proves that the credentials and the
// registry work, and clears the consecutive state, so the budgets measure
// consecutive trouble rather than total trouble.
func noteCopyOutcome(err error) {
	if err == nil {
		firstAuthRejection.Store(0)
		consecutiveCopyFailures.Store(0)
		return
	}
	consecutiveCopyFailures.Add(1)
}

// maxHealthyRunFailures bounds the number of consecutive failed image-copy
// attempts a healthy run can still explain as isolated bad images among
// successes - even each of them burning a long retry chain. At or above this
// many consecutive failures, nothing has succeeded for a very long stretch
// and the run is degraded: a registry, proxy or network outage that no
// individual image can tell apart from a permanent verdict on its own
// content (#1707).
//
// While degraded, the verdict-derived permanent classifications in
// IsErrorRetryable become retryable, bounded by each image's own
// --retry-times budget. Errors that no waiting can fix (cancellation,
// certificate and transport misconfiguration, trust-policy rejections,
// local disk conditions, the expired auth blip window of #1706) keep their
// zero-retry classification unconditionally.
const maxHealthyRunFailures = 256

var consecutiveCopyFailures atomic.Uint64

// isRunDegraded reports whether the run has failed so many consecutive copy
// attempts that no verdict-shaped error can be trusted as terminal.
func isRunDegraded() bool {
	return consecutiveCopyFailures.Load() >= maxHealthyRunFailures
}

// isLocalDiskError reports whether err is a deterministic local filesystem
// condition.
func isLocalDiskError(err error) bool {
	// a missing file or directory (dir:/oci: layouts, archives), an unreadable
	// path, or a full or read-only disk. The upstream classifier fails fast on
	// EACCES, EROFS and ENOSPC through its syscall.Errno handling.
	return errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, fs.ErrPermission) ||
		errors.Is(err, syscall.ENOSPC) ||
		errors.Is(err, syscall.EROFS)
}

// isPermanentErrorCode applies the HTTP status rule of classifyHTTPStatus to a
// registry errcode, excepting the codes that a fresh copy attempt can actually
// fix.
func isPermanentErrorCode(code errcode.ErrorCode) bool {
	switch code {
	case errcodev2.ErrorCodeBlobUnknown, errcodev2.ErrorCodeBlobUploadUnknown, errcodev2.ErrorCodeManifestBlobUnknown,
		errcodev2.ErrorCodeBlobUploadInvalid, errcodev2.ErrorCodeDigestInvalid, errcodev2.ErrorCodeSizeInvalid:
		// A failed upload can succeed when the whole copy is retried: a fresh
		// upload session (Quay expires sessions mid-upload and reports
		// BLOB_UPLOAD_INVALID), a re-read of a source stream that was
		// corrupted in transit (digest or size mismatch), and registries
		// whose eventual consistency reports unknown blobs and uploads while
		// a just-pushed object becomes visible. These were retryable under
		// the previous upstream classifier as well.
		return false
	}
	return classifyHTTPStatus(code.Descriptor().HTTPStatusCode) == permanent
}

// isDeterministicMessage reports whether msg is one of the plain messages
// with which the participating libraries report a deterministic failure.
// Resending an identical request cannot fix any of them. Every match is
// anchored to the exact shape of the producing code, so diagnostic text
// quoting a fragment of a marker cannot match; only the deepest cause's own
// message is ever classified (see classifyMessage).
func isDeterministicMessage(msg string) bool {
	// the source manifest list lacks a requested OS/arch, with the platform
	// pair interpolated; oc-mirror's operand fallback in internal/pkg/batch
	// detects the same message to strip the platform and recopy
	return strings.HasPrefix(msg, "no instances found for platform ") ||
		// the system-image selection found no instance for the platform
		// in a manifest list or image index
		strings.HasPrefix(msg, "no image found in ") ||
		// the delete of a manifest the registry reports as missing, with the
		// reference interpolated
		strings.HasPrefix(msg, "Unable to delete ") &&
			strings.HasSuffix(msg, ". Image may not exist or is not stored with a v2 Schema in a v2 registry") ||
		// a transport that does not support deletion at all
		strings.HasPrefix(msg, "Deleting images not implemented for ") ||
		// the signature cleanup after a successful manifest delete, when the
		// http(s) lookaside has no staging location configured; retrying
		// would re-run the delete against a manifest that is already gone
		strings.HasPrefix(msg, "Writing directly to a ") &&
			strings.HasSuffix(msg, " is not supported. Configure a lookaside-staging: location") ||
		// a signature read, write or delete against a URL scheme no
		// lookaside speaks
		strings.HasPrefix(msg, "Unsupported scheme when ")
}

// c/image's "StatusCode: %d, %q" rewrap of responses whose body could not be
// parsed as an errcode payload (registryHTTPResponseToError) and the "error
// parsing HTTP %d response body" message of the unexported
// *docker.unexpectedHTTPResponseError it wraps.
var httpStatusRE = regexp.MustCompile(
	`^(?:StatusCode: |error parsing HTTP )([1-5][0-9]{2})\b`,
)

// leadingHTTPStatus parses the HTTP status at the very start of msg. Anything
// quoted later in the message (the response body) is never mistaken for the
// status.
func leadingHTTPStatus(msg string) (statusCode int, ok bool) {
	matches := httpStatusRE.FindStringSubmatch(msg)
	if len(matches) == 0 {
		return 0, false
	}
	// Atoi cannot fail because the regex already checks for a number
	code, _ := strconv.Atoi(matches[1])
	return code, true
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

	// The delete keeps the upstream containers/common allowlist as its
	// retry classification, via deleteRetryOptionsFrom, rather than
	// oc-mirror's inverted retry-by-default classifier: a retried delete
	// is not idempotent - c/image resolves a tag reference to a digest on
	// every call, so a retry after a successful manifest delete can delete
	// a replacement manifest pushed under the tag during the backoff. The
	// upstream allowlist fails fast on the deterministic delete failures
	// (missing images, unsupported transports, local cleanup errors); a
	// digest-pinned delete that retries only before the destructive call
	// is tracked as a follow-up.
	return retry.IfNecessary(ctx, func() error {
		err := imageRef.DeleteImage(ctx, sysCtx)
		if err != nil {
			return err
		}
		return nil
	}, deleteRetryOptionsFrom(opts))
}

// deleteRetryOptionsFrom returns the caller's retry options with the
// upstream containers/common classifier, so the destructive delete path
// does not use oc-mirror's inverted classifier; see Mirror.delete for why.
func deleteRetryOptionsFrom(opts *CopyOptions) *retry.Options {
	var ro retry.Options
	if opts.RetryOpts != nil {
		ro = *opts.RetryOpts
	}
	return &ro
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
