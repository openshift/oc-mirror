package mirror

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/distribution/reference"
	"go.podman.io/image/v5/copy"
	"go.podman.io/image/v5/docker"
	"go.podman.io/image/v5/signature"
	"go.podman.io/image/v5/transports/alltransports"
	"go.podman.io/image/v5/types"
)

// errExpiredSignature is returned after the .sig tag repair fails or gives up.
// It is not retryable by default: a copy that failed to repair would re-read
// the same dead tag. An explicit --retry-times does retry it (retryOptionsFrom
// relaxes the classifier for it), so each outer attempt runs a fresh repair.
var errExpiredSignature = errors.New("destination signature tag expired")

const maxSigstoreRepairAttempts = 8

var sigstoreAttachmentTagRE = regexp.MustCompile(`\b([a-z0-9]+-[0-9a-f]{32,}\.sig)\b`)

func (opts *CopyOptions) logInfo(msg string, args ...interface{}) {
	if opts != nil && opts.Log != nil {
		opts.Log.Info(msg, args...)
	}
}

// isExpiredSigstoreTagError reports whether err is the Quay error returned
// when a destination .sig tag has been deleted or expired.
func isExpiredSigstoreTagError(err error) bool {
	_, ok := expiredSigstoreTag(err)
	return ok
}

// expiredSigstoreTag extracts the destination signature tag from the error
// returned when Quay reports that the .sig tag was deleted or expired.
func expiredSigstoreTag(err error) (string, bool) {
	if err == nil ||
		!strings.Contains(err.Error(), "writing signatures") ||
		!strings.Contains(err.Error(), "was deleted or has expired") {
		return "", false
	}
	match := sigstoreAttachmentTagRE.FindStringSubmatch(err.Error())
	if len(match) != 2 {
		return "", false
	}
	return match[1], true
}

// repairExpiredSigstoreTag copies the source .sig tag over the expired
// destination tag and retries the image copy. It runs inside one retry
// attempt so a successful repair does not consume --retry-times.
func repairExpiredSigstoreTag(o *Mirror, ctx context.Context, src, dest string, sourceCtx, destinationCtx *types.SystemContext, opts *CopyOptions, copyImage func() error, err error) error {
	sigTag, ok := expiredSigstoreTag(err)
	if !ok {
		return err
	}

	for attempt := 0; attempt < maxSigstoreRepairAttempts; attempt++ {
		repairErr := o.copySigstoreTag(ctx, src, dest, sigTag, sourceCtx, destinationCtx)
		if repairErr != nil {
			return fmt.Errorf("%w: tag %s: %v; rerun with --remove-signatures to mirror without signatures", errExpiredSignature, sigTag, repairErr)
		}
		opts.logInfo("Recreated expired signature tag %s from the source; retrying image copy with signatures", sigTag)
		err = copyImage()
		if err == nil || opts.RemoveSignatures {
			return err
		}
		sigTag, ok = expiredSigstoreTag(err)
		if !ok {
			return err
		}
	}

	return fmt.Errorf("%w: tag %s: exhausted repair attempts; rerun with --remove-signatures to mirror without signatures", errExpiredSignature, sigTag)
}

// copySigstoreTag copies one signature attachment tag from the source
// repository to the destination using a permissive policy. RemoveSignatures is
// set so copying the attachment does not recurse into signature handling.
func (o *Mirror) copySigstoreTag(ctx context.Context, src, dest, tag string, sourceCtx, destinationCtx *types.SystemContext) (retErr error) {
	srcRef, err := alltransports.ParseImageName(src)
	if err != nil {
		return err
	}
	destRef, err := alltransports.ParseImageName(dest)
	if err != nil {
		return err
	}
	srcNamed, ok := srcRef.DockerReference().(reference.Named)
	if !ok || srcNamed == nil {
		return fmt.Errorf("signature source is not a docker reference")
	}
	destNamed, ok := destRef.DockerReference().(reference.Named)
	if !ok || destNamed == nil {
		return fmt.Errorf("signature destination is not a docker reference")
	}
	srcSigNamed, err := reference.WithTag(reference.TrimNamed(srcNamed), tag)
	if err != nil {
		return err
	}
	destSigNamed, err := reference.WithTag(reference.TrimNamed(destNamed), tag)
	if err != nil {
		return err
	}
	srcSigRef, err := docker.NewReference(srcSigNamed)
	if err != nil {
		return err
	}
	destSigRef, err := docker.NewReference(destSigNamed)
	if err != nil {
		return err
	}

	policyContext, err := signature.NewPolicyContext(&signature.Policy{
		Default: []signature.PolicyRequirement{signature.NewPRInsecureAcceptAnything()},
	})
	if err != nil {
		return err
	}
	defer func() {
		if err := policyContext.Destroy(); err != nil {
			retErr = NoteCloseFailure(retErr, "tearing down policy context for signature copy", err)
		}
	}()

	_, err = o.mc.CopyImage(ctx, policyContext, destSigRef, srcSigRef, &copy.Options{
		RemoveSignatures:   true,
		ImageListSelection: copy.CopyAllImages,
		SourceCtx:          sourceCtx,
		DestinationCtx:     destinationCtx,
		ReportWriter:       io.Discard,
	})
	if err != nil {
		return fmt.Errorf("copy signature tag %s: %w", tag, err)
	}
	return nil
}
