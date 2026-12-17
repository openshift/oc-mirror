package batch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
	"github.com/openshift/oc-mirror/v2/internal/pkg/errcode"
	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/openshift/oc-mirror/v2/internal/pkg/mirror"
)

// TestOCPBUGS53455_RebuiltCatalogPreserveDigests tests that rebuilt operator catalogs
// have PreserveDigests set to false to allow manifest format conversions.
// This prevents the error: "Manifest list must be converted to type ... but we cannot modify it: Instructed to preserve digests"
func TestOCPBUGS53455_RebuiltCatalogPreserveDigests(t *testing.T) {
	log := clog.New("trace")

	global := &mirror.GlobalOptions{SecurePolicy: false, Quiet: false}
	_, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := mirror.RetryFlags()

	tempDir := t.TempDir()
	timestampStr := time.Now().Format("20060102_150405")

	tests := []struct {
		name                     string
		catalogImage             v2alpha1.CopyImageSchema
		expectedPreserveDigests  bool
		expectedRemoveSignatures bool
		description              string
	}{
		{
			name: "Rebuilt catalog should have PreserveDigests=false",
			catalogImage: v2alpha1.CopyImageSchema{
				Source:      consts.DockerProtocol + "localhost:55000/redhat/redhat-operator-index@sha256:rebuilthash",
				Origin:      consts.DockerProtocol + "registry.redhat.io/redhat/redhat-operator-index:v4.17",
				Destination: consts.DockerProtocol + "nexus:8082/redhat/redhat-operator-index:v4.17",
				Type:        v2alpha1.TypeOperatorCatalog,
				RebuiltTag:  "sha256-rebuilthash.tag", // This indicates a rebuilt catalog
			},
			expectedPreserveDigests:  false, // CRITICAL: Must be false to allow format conversion
			expectedRemoveSignatures: true,
			description:              "Rebuilt catalogs need format conversion support for registries like Nexus",
		},
		{
			name: "Non-rebuilt catalog should have PreserveDigests=true (default)",
			catalogImage: v2alpha1.CopyImageSchema{
				Source:      consts.DockerProtocol + "registry.redhat.io/redhat/redhat-operator-index:v4.17",
				Origin:      consts.DockerProtocol + "registry.redhat.io/redhat/redhat-operator-index:v4.17",
				Destination: consts.DockerProtocol + "nexus:8082/redhat/redhat-operator-index:v4.17",
				Type:        v2alpha1.TypeOperatorCatalog,
				RebuiltTag:  "", // Empty RebuiltTag means it's not rebuilt
			},
			expectedPreserveDigests:  true, // Default behavior
			expectedRemoveSignatures: false,
			description:              "Non-rebuilt catalogs should preserve digests",
		},
		{
			name: "Operator bundle should always have PreserveDigests=true",
			catalogImage: v2alpha1.CopyImageSchema{
				Source:      consts.DockerProtocol + "registry.redhat.io/rhbk/keycloak-operator-bundle@sha256:somehash",
				Origin:      consts.DockerProtocol + "registry.redhat.io/rhbk/keycloak-operator-bundle@sha256:somehash",
				Destination: consts.DockerProtocol + "nexus:8082/rhbk/keycloak-operator-bundle@sha256:somehash",
				Type:        v2alpha1.TypeOperatorBundle,
				RebuiltTag:  "",
			},
			expectedPreserveDigests:  true,
			expectedRemoveSignatures: false,
			description:              "Operator bundles must preserve digests for signature verification",
		},
		{
			name: "Operator related image should always have PreserveDigests=true",
			catalogImage: v2alpha1.CopyImageSchema{
				Source:      consts.DockerProtocol + "registry.redhat.io/rhbk/keycloak@sha256:imagehash",
				Origin:      consts.DockerProtocol + "registry.redhat.io/rhbk/keycloak@sha256:imagehash",
				Destination: consts.DockerProtocol + "nexus:8082/rhbk/keycloak@sha256:imagehash",
				Type:        v2alpha1.TypeOperatorRelatedImage,
				RebuiltTag:  "",
			},
			expectedPreserveDigests:  true,
			expectedRemoveSignatures: false,
			description:              "Related images must preserve digests",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create mock that captures the CopyOptions passed to Mirror.Run
			mirrorMock := new(MirrorMock)
			var capturedOpts *mirror.CopyOptions

			// Setup mock to capture the options passed to Run
			mirrorMock.On("Run", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.MatchedBy(func(opts *mirror.CopyOptions) bool {
				capturedOpts = opts
				return true
			})).Return(nil)

			opts := mirror.CopyOptions{
				Global:              global,
				DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
				SrcImage:            srcOpts,
				DestImage:           destOpts,
				RetryOpts:           retryOpts,
				Destination:         consts.DockerProtocol + "nexus:8082",
				Dev:                 false,
				Mode:                mirror.MirrorToMirror,
				Function:            "copy",
			}

			collectorSchema := v2alpha1.CollectorSchema{
				AllImages: []v2alpha1.CopyImageSchema{tt.catalogImage},
			}

			w := &ChannelConcurrentBatch{
				Log:              log,
				LogsDir:          tempDir,
				Mirror:           mirrorMock,
				MaxGoroutines:    1,
				SynchedTimeStamp: timestampStr,
			}

			// Execute the worker
			_, err := w.Worker(context.Background(), collectorSchema, opts)
			assert.NoError(t, err, tt.description)

			// Verify Mock was called
			mirrorMock.AssertExpectations(t)

			// CRITICAL ASSERTIONS: Verify PreserveDigests and RemoveSignatures flags
			assert.NotNil(t, capturedOpts, "CopyOptions should have been captured")
			assert.Equal(t, tt.expectedPreserveDigests, capturedOpts.PreserveDigests,
				"PreserveDigests flag mismatch for %s: %s", tt.catalogImage.Type, tt.description)
			assert.Equal(t, tt.expectedRemoveSignatures, capturedOpts.RemoveSignatures,
				"RemoveSignatures flag mismatch for %s: %s", tt.catalogImage.Type, tt.description)
		})
	}
}

// errNoMatchingPlatform is what the copy library returns for a manifest list
// that has no instance for any of the requested platforms.
var errNoMatchingPlatform = errors.New("preparing instances for copy: no instances found for platform linux/amd64")

const (
	operandRef = consts.DockerProtocol + "registry/ns/arm64-only-operand@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea"
	bundleRef  = consts.DockerProtocol + "registry/ns/bundle@sha256:a30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebeb"
	controlRef = consts.DockerProtocol + "registry/ns/controller@sha256:b30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebec"
)

// resolverStub answers a fixed verdict and counts how often it was asked, so
// the tests can assert the worker only pays for resolution on a platform miss.
type resolverStub struct {
	operand bool
	err     error
	mu      sync.Mutex
	calls   int
}

func (r *resolverStub) IsOperand(_ context.Context, _ string, _ map[string]string) (bool, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return r.operand, r.err
}

func (r *resolverStub) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func platformFilterOpts(t *testing.T) mirror.CopyOptions {
	t.Helper()
	global := &mirror.GlobalOptions{SecurePolicy: false, Quiet: false}
	_, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := mirror.RetryFlags()

	return mirror.CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Destination:         "oci:test",
		Mode:                mirror.MirrorToMirror,
		Function:            "copy",
	}
}

// operandSchema builds a collector schema holding one image that will fail on
// platform, the bundle that lists it, and one other operator image. Everything
// is typed as the collector leaves it: classification now happens at copy time.
func operandSchema() v2alpha1.CollectorSchema {
	images := []v2alpha1.CopyImageSchema{
		{Source: operandRef, Origin: operandRef, Destination: "docker://dest/operand", Type: v2alpha1.TypeOperatorRelatedImage},
		{Source: controlRef, Origin: controlRef, Destination: "docker://dest/controller", Type: v2alpha1.TypeOperatorRelatedImage},
		{Source: bundleRef, Origin: bundleRef, Destination: "docker://dest/bundle", Type: v2alpha1.TypeOperatorBundle},
	}

	return v2alpha1.CollectorSchema{
		AllImages:           images,
		TotalOperatorImages: len(images),
		PlatformFilters: map[string][]v2alpha1.InstancePlatformFilter{
			operandRef: {{OS: "linux", Architecture: "amd64"}},
		},
		CopyImageSchemaMap: v2alpha1.CopyImageSchemaMap{
			OperatorsByImage: map[string]map[string]struct{}{
				operandRef: {"some-operator": struct{}{}},
			},
			// Links the image to its bundle: this is what the worker hands the
			// resolver, and without the skip it is what drops the bundle.
			BundlesByImage: map[string]map[string]string{
				operandRef: {bundleRef: "some-operator.v1.0.0"},
			},
		},
	}
}

func TestWorkerSkipsOperandWithNoMatchingPlatform(t *testing.T) {
	log := clog.New("trace")
	timestampStr := time.Now().Format("20060102_150405")
	opts := platformFilterOpts(t)

	// Fails the named image on platform, succeeds for everything else.
	newMirror := func(failing string) *MirrorMock {
		m := new(MirrorMock)
		m.On("Run", mock.Anything, failing, mock.Anything, mock.Anything, mock.Anything).Return(errNoMatchingPlatform)
		m.On("Run", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		return m
	}

	newWorker := func(t *testing.T, m *MirrorMock, r *resolverStub) (BatchInterface, string) {
		t.Helper()
		logsDir := t.TempDir()
		// A nil *resolverStub must be passed as a nil interface, not as a
		// non-nil interface holding a nil pointer.
		var resolver OperandResolver
		if r != nil {
			resolver = r
		}
		return New(ChannelConcurrentWorker, log, logsDir, m, uint(8), timestampStr, resolver), logsDir
	}

	t.Run("a proven operand is skipped and its bundle still mirrored", func(t *testing.T) {
		resolver := &resolverStub{operand: true}
		w, _ := newWorker(t, newMirror(operandRef), resolver)

		copied, err := w.Worker(context.Background(), operandSchema(), opts)

		require.NoError(t, err, "a skipped operand must not fail the batch")

		origins := make([]string, 0, len(copied.AllImages))
		for _, img := range copied.AllImages {
			origins = append(origins, img.Origin)
		}
		assert.NotContains(t, origins, operandRef, "the operand was not mirrored")
		assert.Contains(t, origins, bundleRef, "the bundle must still be mirrored")
		assert.Contains(t, origins, controlRef)

		// 3 operator images in, 1 skipped, so 2 counted as copied.
		assert.Equal(t, 2, copied.TotalOperatorImages)

		require.Len(t, copied.OperandPlatforms, 1)
		assert.Contains(t, copied.OperandPlatforms, operandRef)
		assert.Empty(t, copied.OperandPlatforms[operandRef], "no platforms means wholly skipped")
	})

	t.Run("the resolver is only consulted on a platform miss", func(t *testing.T) {
		resolver := &resolverStub{operand: true}
		m := new(MirrorMock)
		m.On("Run", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		w, _ := newWorker(t, m, resolver)

		_, err := w.Worker(context.Background(), operandSchema(), opts)

		require.NoError(t, err)
		assert.Zero(t, resolver.callCount(),
			"a clean mirror must never pay for a bundle pull")
	})

	t.Run("an image the operator runs fails, naming the operator", func(t *testing.T) {
		resolver := &resolverStub{operand: false}
		w, logsDir := newWorker(t, newMirror(operandRef), resolver)

		copied, err := w.Worker(context.Background(), operandSchema(), opts)

		require.Error(t, err, "a controller image with no matching platform is a real failure")
		assert.Empty(t, copied.OperandPlatforms)

		reported := readMirroringErrors(t, logsDir)
		assert.Contains(t, reported, `operator "some-operator" does not support linux/amd64`)
		assert.Contains(t, reported, "no instances found for platform",
			"the original cause must stay in the chain")
	})

	t.Run("a resolver failure never becomes a skip", func(t *testing.T) {
		resolver := &resolverStub{err: errors.New("bundle pull failed")}
		w, logsDir := newWorker(t, newMirror(operandRef), resolver)

		copied, err := w.Worker(context.Background(), operandSchema(), opts)

		require.Error(t, err, "we could not prove it is an operand, so it must fail")
		assert.Empty(t, copied.OperandPlatforms)

		// We only know the image has no matching instance, so the report must
		// not claim the operator lacks support for the platform.
		reported := readMirroringErrors(t, logsDir)
		assert.Contains(t, reported, "no instances found for platform")
		assert.NotContains(t, reported, "does not support",
			"an unreadable bundle proves nothing about the operator")
	})

	t.Run("the same error on an additional image still fails the batch", func(t *testing.T) {
		schema := v2alpha1.CollectorSchema{
			AllImages: []v2alpha1.CopyImageSchema{
				{Source: operandRef, Origin: operandRef, Destination: "docker://dest/additional", Type: v2alpha1.TypeGeneric},
			},
			TotalAdditionalImages: 1,
			PlatformFilters: map[string][]v2alpha1.InstancePlatformFilter{
				operandRef: {{OS: "linux", Architecture: "amd64"}},
			},
		}

		resolver := &resolverStub{operand: true}
		w, _ := newWorker(t, newMirror(operandRef), resolver)

		copied, err := w.Worker(context.Background(), schema, opts)

		require.Error(t, err, "the user named this image explicitly, so a platform miss is a config error")
		assert.Empty(t, copied.OperandPlatforms)
		assert.Zero(t, resolver.callCount(), "an additional image is never an operand")
	})

	t.Run("an operand failing for any other reason still fails the batch", func(t *testing.T) {
		resolver := &resolverStub{operand: true}
		m := new(MirrorMock)
		m.On("Run", mock.Anything, operandRef, mock.Anything, mock.Anything, mock.Anything).Return(errors.New("manifest unknown"))
		m.On("Run", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		w, _ := newWorker(t, m, resolver)

		copied, err := w.Worker(context.Background(), operandSchema(), opts)

		require.Error(t, err, "only a platform mismatch is skippable")
		assert.Empty(t, copied.OperandPlatforms)
	})

	t.Run("no platform filter means the error is never downgraded", func(t *testing.T) {
		schema := operandSchema()
		schema.PlatformFilters = nil

		resolver := &resolverStub{operand: true}
		w, _ := newWorker(t, newMirror(operandRef), resolver)

		_, err := w.Worker(context.Background(), schema, opts)

		require.Error(t, err)
	})

	// Unclassified images must
	// fail without blaming the operator.
	for _, tt := range []struct {
		name     string
		withStub bool
		d2m      bool
		noBundle bool
	}{
		{name: "no resolver configured"},
		{name: "disk to mirror cannot reach the registry", withStub: true, d2m: true},
		{name: "no bundle lists the image", withStub: true, noBundle: true},
	} {
		t.Run("unclassified: "+tt.name, func(t *testing.T) {
			schema := operandSchema()
			if tt.noBundle {
				schema.CopyImageSchemaMap.BundlesByImage = nil
			}
			runOpts := opts
			if tt.d2m {
				runOpts = platformFilterOpts(t)
				runOpts.Mode = mirror.DiskToMirror
			}

			var resolver *resolverStub
			if tt.withStub {
				resolver = &resolverStub{operand: true}
			}
			w, logsDir := newWorker(t, newMirror(operandRef), resolver)

			copied, err := w.Worker(context.Background(), schema, runOpts)

			require.Error(t, err)
			assert.Empty(t, copied.OperandPlatforms, "nothing proved it is an operand")
			if resolver != nil {
				assert.Zero(t, resolver.callCount())
			}

			reported := readMirroringErrors(t, logsDir)
			assert.Contains(t, reported, "no instances found for platform")
			assert.NotContains(t, reported, "does not support",
				"nothing showed the operator runs this image")
		})
	}
}

func TestWorkerMirrorsAvailableOperandPlatforms(t *testing.T) {
	for _, mode := range []string{mirror.MirrorToMirror, mirror.MirrorToDisk} {
		t.Run(mode, func(t *testing.T) {
			schema := operandSchema()
			requested := []v2alpha1.InstancePlatformFilter{
				{OS: "linux", Architecture: "amd64"},
				{OS: "linux", Architecture: "arm64"},
			}
			schema.PlatformFilters[operandRef] = requested
			opts := platformFilterOpts(t)
			opts.Mode = mode
			m := new(MirrorMock)
			m.On("Run", mock.Anything, operandRef, mock.Anything, mirror.CopyMode,
				mock.MatchedBy(func(o *mirror.CopyOptions) bool {
					return slices.Equal(o.InstancePlatforms, []string{"linux/amd64", "linux/arm64"})
				})).Return(platformMiss("linux/arm64")).Once()
			m.On("Run", mock.Anything, operandRef, mock.Anything, mirror.CopyMode,
				mock.MatchedBy(func(o *mirror.CopyOptions) bool {
					return slices.Equal(o.InstancePlatforms, []string{"linux/amd64"}) && o.PreserveDigests
				})).Return(nil).Once()
			for _, ref := range []string{bundleRef, controlRef} {
				m.On("Run", mock.Anything, ref, mock.Anything, mirror.CopyMode, mock.Anything).Return(nil).Once()
			}
			resolver := &resolverStub{operand: true}
			w := New(ChannelConcurrentWorker, clog.New("trace"), t.TempDir(), m, 8, "test", resolver)
			copied, err := w.Worker(context.Background(), schema, opts)
			require.NoError(t, err)
			assert.Len(t, copied.AllImages, 3, "partial operands and their bundles must remain mirrored")
			assert.Equal(t, 3, copied.TotalOperatorImages)
			require.Len(t, copied.OperandPlatforms, 1)
			assert.Equal(t, requested[:1], copied.OperandPlatforms[operandRef])
			assert.Equal(t, requested[:1], copied.PlatformFilters[operandRef], "archive only the selected platforms")
			assert.Equal(t, requested, schema.PlatformFilters[operandRef], "do not modify shared collector filters")
			assert.Equal(t, 1, resolver.callCount())
			m.AssertExpectations(t)
		})
	}
}

func TestWorkerNeverSkipsBundlePlatforms(t *testing.T) {
	schema := operandSchema()
	schema.PlatformFilters[bundleRef] = schema.PlatformFilters[operandRef]
	schema.CopyImageSchemaMap.BundlesByImage[bundleRef] = map[string]string{bundleRef: "some-operator.v1.0.0"}
	m := new(MirrorMock)
	for _, ref := range []string{operandRef, controlRef} {
		m.On("Run", mock.Anything, ref, mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()
	}
	m.On("Run", mock.Anything, bundleRef, mock.Anything, mock.Anything, mock.Anything).Return(errNoMatchingPlatform).Once()
	resolver := &resolverStub{operand: true}
	w := New(ChannelConcurrentWorker, clog.New("trace"), t.TempDir(), m, 8, "test", resolver)
	copied, err := w.Worker(context.Background(), schema, platformFilterOpts(t))
	require.Error(t, err)
	assert.Empty(t, copied.OperandPlatforms)
	assert.Zero(t, resolver.callCount(), "a bundle must never be classified as an operand")
	m.AssertExpectations(t)
}

// readMirroringErrors returns the contents of the error report the worker
// writes when a batch fails.
func readMirroringErrors(t *testing.T, logsDir string) string {
	t.Helper()
	entries, err := os.ReadDir(logsDir)
	require.NoError(t, err)

	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "mirroring_errors_") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(logsDir, entry.Name()))
		require.NoError(t, err)
		return string(data)
	}

	t.Fatalf("no mirroring errors file written to %s", logsDir)
	return ""
}

var (
	errReleaseCopy = errors.New("release copy failed")
	errImageCopy   = errors.New("image copy failed")
)

// gatedMirror is a fake copier. The first copy of an image that has a gate
// blocks until the gate is opened, so a test decides which copies are in flight.
type gatedMirror struct {
	mu      sync.Mutex
	calls   map[string]int
	gates   map[string]chan struct{}
	results map[string][]error // Returned by successive copies of an image; nil afterwards.
}

func newGatedMirror() *gatedMirror {
	return &gatedMirror{
		calls:   map[string]int{},
		gates:   map[string]chan struct{}{},
		results: map[string][]error{},
	}
}

func (g *gatedMirror) Run(_ context.Context, src, _ string, _ mirror.Mode, _ *mirror.CopyOptions) error {
	g.mu.Lock()
	n := g.calls[src]
	g.calls[src] = n + 1
	gate := g.gates[src]
	var err error
	if results := g.results[src]; n < len(results) {
		err = results[n]
	}
	g.mu.Unlock()

	if gate != nil && n == 0 {
		<-gate
	}
	return err
}

func (g *gatedMirror) Check(context.Context, string, *mirror.CopyOptions, bool) (bool, error) {
	return true, nil
}

func (g *gatedMirror) callCount(src string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[src]
}

// open lets the gated copy of src finish.
func (g *gatedMirror) open(src string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	close(g.gates[src])
	delete(g.gates, src)
}

// openAll lets every remaining gated copy finish.
func (g *gatedMirror) openAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for src, gate := range g.gates {
		close(gate)
		delete(g.gates, src)
	}
}

// warningRecorder records warnings. Workers log them concurrently.
type warningRecorder struct {
	clog.PluggableLoggerInterface
	mu       sync.Mutex
	warnings []string
}

func (l *warningRecorder) Warn(msg string, args ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(msg, args...))
}

func (l *warningRecorder) count(substr string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, warning := range l.warnings {
		if strings.Contains(warning, substr) {
			n++
		}
	}
	return n
}

func testImage(name string, imgType v2alpha1.ImageType) v2alpha1.CopyImageSchema {
	ref := consts.DockerProtocol + "registry/ns/" + name + "@sha256:" + strings.Repeat("0", 64)
	return v2alpha1.CopyImageSchema{Source: ref, Origin: ref, Destination: consts.DockerProtocol + "dest/ns/" + name, Type: imgType}
}

type workerOutcome struct {
	copied v2alpha1.CollectorSchema
	err    error
}

func startWorker(w BatchInterface, schema v2alpha1.CollectorSchema, opts mirror.CopyOptions) <-chan workerOutcome {
	done := make(chan workerOutcome, 1)
	go func() {
		copied, err := w.Worker(context.Background(), schema, opts)
		done <- workerOutcome{copied: copied, err: err}
	}()
	return done
}

// releaseDrainSlots is the number of copies allowed to run at once in
// TestWorkerReleaseFailureDrainsInFlightResults; all of them are in flight
// when the first release failure is read.
const releaseDrainSlots = 7

// releaseDrainFixture holds more images than worker slots. The first
// releaseDrainSlots images are in flight when the first release failure is
// read. The next one is scheduled when that failed copy frees its slot and races
// with the cancellation, so it may or may not be copied. The last two are never
// copied: a worker may still be started for one of them, but it sees the
// cancellation and returns before copying.
type releaseDrainFixture struct {
	relFirst, relLate                v2alpha1.CopyImageSchema
	opOK, opPartial, opSkipped       v2alpha1.CopyImageSchema
	addOK, addFailed                 v2alpha1.CopyImageSchema
	next, neverAdditional, neverHelm v2alpha1.CopyImageSchema

	inFlight []v2alpha1.CopyImageSchema
	schema   v2alpha1.CollectorSchema
	mirror   *gatedMirror
}

func newReleaseDrainFixture() *releaseDrainFixture {
	f := &releaseDrainFixture{
		relFirst:        testImage("release-first", v2alpha1.TypeOCPReleaseContent),
		relLate:         testImage("release-late", v2alpha1.TypeOCPRelease),
		opOK:            testImage("operator-ok", v2alpha1.TypeOperatorRelatedImage),
		opPartial:       testImage("operator-partial", v2alpha1.TypeOperatorRelatedImage),
		opSkipped:       testImage("operator-skipped", v2alpha1.TypeOperatorRelatedImage),
		addOK:           testImage("additional-ok", v2alpha1.TypeGeneric),
		addFailed:       testImage("additional-failed", v2alpha1.TypeGeneric),
		next:            testImage("additional-next", v2alpha1.TypeGeneric),
		neverAdditional: testImage("additional-never", v2alpha1.TypeGeneric),
		neverHelm:       testImage("helm-never", v2alpha1.TypeHelmImage),
		mirror:          newGatedMirror(),
	}
	f.inFlight = []v2alpha1.CopyImageSchema{f.relFirst, f.relLate, f.opOK, f.opPartial, f.opSkipped, f.addOK, f.addFailed}
	all := append(slices.Clone(f.inFlight), f.next, f.neverAdditional, f.neverHelm)

	amd64 := v2alpha1.InstancePlatformFilter{OS: "linux", Architecture: "amd64"}
	arm64 := v2alpha1.InstancePlatformFilter{OS: "linux", Architecture: "arm64"}
	f.schema = v2alpha1.CollectorSchema{
		AllImages:             all,
		TotalReleaseImages:    2,
		TotalOperatorImages:   3,
		TotalAdditionalImages: 4,
		TotalHelmImages:       1,
		PlatformFilters: map[string][]v2alpha1.InstancePlatformFilter{
			f.opPartial.Origin: {amd64, arm64},
			f.opSkipped.Origin: {amd64},
		},
		CopyImageSchemaMap: v2alpha1.CopyImageSchemaMap{
			BundlesByImage: map[string]map[string]string{
				f.opPartial.Origin: {"registry/ns/bundle-partial": "partial.v1.0.0"},
				f.opSkipped.Origin: {"registry/ns/bundle-skipped": "skipped.v1.0.0"},
			},
		},
	}

	for _, img := range all {
		f.mirror.gates[img.Source] = make(chan struct{})
	}
	f.mirror.results[f.relFirst.Source] = []error{errReleaseCopy}
	f.mirror.results[f.relLate.Source] = []error{errReleaseCopy}
	f.mirror.results[f.addFailed.Source] = []error{errImageCopy}
	// The operand lacks arm64: the retry with amd64 only succeeds.
	f.mirror.results[f.opPartial.Source] = []error{platformMiss("linux/arm64"), nil}
	// The operand lacks its only requested platform, so it is skipped.
	f.mirror.results[f.opSkipped.Source] = []error{platformMiss("linux/amd64")}
	return f
}

// assertCopies checks which images were handed to the copier, and how often.
func (f *releaseDrainFixture) assertCopies(t *testing.T, nextStarted bool) {
	t.Helper()
	nextCopies := 0
	if nextStarted {
		nextCopies = 1
	}
	want := map[string]int{
		f.relFirst.Source: 1, f.relLate.Source: 1, f.opOK.Source: 1,
		f.opPartial.Source: 2, // The first attempt and the amd64-only retry.
		f.opSkipped.Source: 1, f.addOK.Source: 1, f.addFailed.Source: 1,
		f.next.Source: nextCopies, f.neverAdditional.Source: 0, f.neverHelm.Source: 0,
	}
	for src, n := range want {
		assert.Equalf(t, n, f.mirror.callCount(src), "copies of %s", src)
	}
}

// assertDrained checks that the results of every copy that was started are
// accounted for, whether they arrived before or after the release failure.
func (f *releaseDrainFixture) assertDrained(t *testing.T, out workerOutcome, nextStarted bool, logsDir string) {
	t.Helper()
	wantCopied := []v2alpha1.CopyImageSchema{f.opOK, f.opPartial, f.addOK}
	wantAdditional := 1
	if nextStarted {
		wantCopied = append(wantCopied, f.next)
		wantAdditional = 2
	}
	copied := out.copied
	assert.ElementsMatch(t, wantCopied, copied.AllImages)
	assert.Zero(t, copied.TotalReleaseImages)
	assert.Equal(t, 2, copied.TotalOperatorImages)
	assert.Equal(t, wantAdditional, copied.TotalAdditionalImages)
	assert.Zero(t, copied.TotalHelmImages)

	amd64Only := []v2alpha1.InstancePlatformFilter{{OS: "linux", Architecture: "amd64"}}
	assert.Len(t, copied.OperandPlatforms, 2)
	assert.Equal(t, amd64Only, copied.OperandPlatforms[f.opPartial.Origin])
	assert.Contains(t, copied.OperandPlatforms, f.opSkipped.Origin)
	assert.Empty(t, copied.OperandPlatforms[f.opSkipped.Origin], "no platforms means wholly skipped")
	assert.Equal(t, amd64Only, copied.PlatformFilters[f.opPartial.Origin])
	assert.Len(t, f.schema.PlatformFilters[f.opPartial.Origin], 2, "do not modify shared collector filters")

	var batchErr *BatchError
	require.ErrorAs(t, out.err, &batchErr)
	assert.Equal(t, 2, batchErr.releaseCountDiff)
	assert.Zero(t, batchErr.operatorCountDiff, "2 operator images copied and 1 skipped")
	assert.Equal(t, 4-wantAdditional, batchErr.additionalImgCountDiff)
	assert.Equal(t, 1, batchErr.helmCountDiff)
	assert.Equal(t, errcode.ReleaseErr|errcode.AdditionalImgErr|errcode.HelmErr, batchErr.ExitCode())

	report := readMirroringErrors(t, logsDir)
	assert.Equal(t, 3, strings.Count(report, "error mirroring image"))
	for _, img := range []v2alpha1.CopyImageSchema{f.relFirst, f.relLate, f.addFailed} {
		assert.Contains(t, report, img.Origin)
	}
}

// A release image failure stops scheduling new copies, but the results of
// copies that had already started must still be counted and reported.
func TestWorkerReleaseFailureDrainsInFlightResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newReleaseDrainFixture()
		// Unblock every copy if an assertion stops the test early, so the bubble
		// can exit and report the failure instead of deadlocking.
		defer f.mirror.openAll()
		require.Len(t, f.inFlight, releaseDrainSlots)
		log := &warningRecorder{PluggableLoggerInterface: clog.New("info")}
		resolver := &resolverStub{operand: true}
		logsDir := t.TempDir()
		w := New(ChannelConcurrentWorker, log, logsDir, f.mirror, releaseDrainSlots, "drain", resolver)

		done := startWorker(w, f.schema, platformFilterOpts(t))

		// Every slot holds a copy blocked in the copier; nothing else is scheduled.
		synctest.Wait()
		for _, img := range f.inFlight {
			require.Equalf(t, 1, f.mirror.callCount(img.Source), "%s should be in flight", img.Origin)
		}
		require.Zero(t, f.mirror.callCount(f.next.Source))

		// Once everything is idle again, the first release failure has been read
		// and scheduling cancelled while the other copies are still blocked: their
		// results can only arrive after the failure.
		f.mirror.open(f.relFirst.Source)
		synctest.Wait()
		// The image scheduled into the freed slot races with the cancellation.
		// Either outcome is valid; both are checked exactly.
		nextStarted := f.mirror.callCount(f.next.Source) == 1
		t.Logf("image scheduled after the release failure was copied: %v", nextStarted)

		f.mirror.openAll()
		var out workerOutcome
		select {
		case out = <-done:
		case <-time.After(time.Minute): // Fake time: only reached if the worker is stuck.
			t.Fatal("Worker did not return after every copy finished")
		}

		f.assertCopies(t, nextStarted)
		f.assertDrained(t, out, nextStarted, logsDir)
		assert.Equal(t, 1, log.count(fmt.Sprintf(releaseAbortedMsg, "copying")), "one warning, even for two release failures")
		assert.Equal(t, 2, resolver.callCount())
	})
}

func exitCodeOf(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var batchErr *BatchError
	require.ErrorAs(t, err, &batchErr)
	return batchErr.ExitCode()
}

// Failures of other image types never stop the batch: every image is copied
// and no early-stop warning is logged.
func TestWorkerNonReleaseFailuresKeepCopying(t *testing.T) {
	release := testImage("release", v2alpha1.TypeOCPRelease)
	operator := testImage("operator", v2alpha1.TypeOperatorRelatedImage)
	additional := testImage("additional", v2alpha1.TypeGeneric)
	otherAdditional := testImage("other-additional", v2alpha1.TypeGeneric)
	helm := testImage("helm", v2alpha1.TypeHelmImage)
	images := []v2alpha1.CopyImageSchema{release, operator, additional, otherAdditional, helm}
	schema := v2alpha1.CollectorSchema{
		AllImages:             images,
		TotalReleaseImages:    1,
		TotalOperatorImages:   1,
		TotalAdditionalImages: 2,
		TotalHelmImages:       1,
	}

	for _, tt := range []struct {
		name     string
		failing  string
		wantExit int
	}{
		{name: "no failure"},
		{name: "operator image fails", failing: operator.Source, wantExit: errcode.OperatorErr},
		{name: "additional image fails", failing: additional.Source, wantExit: errcode.AdditionalImgErr},
		{name: "helm image fails", failing: helm.Source, wantExit: errcode.HelmErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newGatedMirror()
			if tt.failing != "" {
				m.results[tt.failing] = []error{errImageCopy}
			}
			log := &warningRecorder{PluggableLoggerInterface: clog.New("info")}
			// Fewer slots than images.
			w := New(ChannelConcurrentWorker, log, t.TempDir(), m, 2, "keep-copying", nil)

			copied, err := w.Worker(context.Background(), schema, platformFilterOpts(t))

			for _, img := range images {
				assert.Equalf(t, 1, m.callCount(img.Source), "copies of %s", img.Origin)
			}
			want := slices.DeleteFunc(slices.Clone(images), func(img v2alpha1.CopyImageSchema) bool {
				return img.Source == tt.failing
			})
			assert.ElementsMatch(t, want, copied.AllImages)
			assert.Equal(t, tt.wantExit, exitCodeOf(t, err))
			assert.Zero(t, log.count("stopped scheduling new images"), "no early-stop warning")
		})
	}
}

// The early-stop warning names the operation the batch was running.
func TestWorkerReleaseFailureWarningNamesOperation(t *testing.T) {
	release := testImage("release", v2alpha1.TypeOCPRelease)
	schema := v2alpha1.CollectorSchema{AllImages: []v2alpha1.CopyImageSchema{release}, TotalReleaseImages: 1}

	for _, tt := range []struct {
		function  string
		operation string
	}{
		{function: string(mirror.CopyMode), operation: "copying"},
		{function: string(mirror.DeleteMode), operation: "deleting"},
	} {
		t.Run(tt.function, func(t *testing.T) {
			m := newGatedMirror()
			m.results[release.Source] = []error{errReleaseCopy}
			log := &warningRecorder{PluggableLoggerInterface: clog.New("info")}
			opts := platformFilterOpts(t)
			opts.Function = tt.function
			w := New(ChannelConcurrentWorker, log, t.TempDir(), m, 1, "warning", nil)

			_, err := w.Worker(context.Background(), schema, opts)

			require.Error(t, err)
			assert.Equal(t, 1, log.count(fmt.Sprintf(releaseAbortedMsg, tt.operation)))
			assert.Equal(t, 1, log.count("stopped scheduling new images"), "exactly one early-stop warning")
		})
	}
}
