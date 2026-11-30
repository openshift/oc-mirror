package cli

import (
	"errors"
	"fmt"

	"github.com/openshift/oc-mirror/v2/internal/pkg/errcode"
)

type NormalStorageInterruptError struct {
	message string
}

func (e *NormalStorageInterruptError) Error() string {
	return e.message
}

func NormalStorageInterruptErrorf(format string, a ...any) *NormalStorageInterruptError {
	return &NormalStorageInterruptError{
		message: fmt.Sprintf(format, a...),
	}
}

func (e *NormalStorageInterruptError) Is(err error) bool {
	_, ok := err.(*NormalStorageInterruptError)
	return ok
}

// CodeExiter is an interface implemented by errors that result in an exit code
type CodeExiter interface {
	ExitCode() int
}

// CollectionError is an aggregator of collection errors per type.
type CollectionError struct {
	ReleaseErr       error
	OperatorErr      error
	AdditionalImgErr error
	HelmErr          error
}

func (e *CollectionError) Error() string {
	return fmt.Sprintf("collection error: %s", errors.Join(e.ReleaseErr, e.OperatorErr, e.AdditionalImgErr, e.HelmErr))
}

func (e *CollectionError) ExitCode() int {
	if e == nil {
		return 0
	}

	exitCode := 0
	if e.ReleaseErr != nil {
		exitCode |= errcode.ReleaseErr
	}
	if e.OperatorErr != nil {
		exitCode |= errcode.OperatorErr
	}
	if e.AdditionalImgErr != nil {
		exitCode |= errcode.AdditionalImgErr
	}
	if e.HelmErr != nil {
		exitCode |= errcode.HelmErr
	}
	return exitCode
}

// postBatchError reports a failure that happened after a mirror to disk batch with
// only non-release errors, e.g. while building the archive. It keeps both errors and
// the exit code of the batch error, plus the generic bit for the later failure.
type postBatchError struct {
	err      error
	batchErr error
}

func (e *postBatchError) Error() string {
	return errors.Join(e.err, e.batchErr).Error()
}

func (e *postBatchError) Unwrap() []error {
	return []error{e.err, e.batchErr}
}

func (e *postBatchError) ExitCode() int {
	exitCode := errcode.GenericErr
	var exiter CodeExiter
	if errors.As(e.batchErr, &exiter) {
		exitCode |= exiter.ExitCode()
	}
	return exitCode
}

// joinBatchError returns err when there is no batch error and the batch error,
// unchanged, when err is nil. When both are set it keeps both, so that neither the
// later failure nor the exit code of the batch error is lost.
func joinBatchError(err, batchErr error) error {
	switch {
	case batchErr == nil:
		return err
	case err == nil:
		return batchErr
	default:
		return &postBatchError{err: err, batchErr: batchErr}
	}
}
