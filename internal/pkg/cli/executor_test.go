package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otiai10/copy"

	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
	"github.com/openshift/oc-mirror/v2/internal/pkg/folder"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
	"github.com/openshift/oc-mirror/v2/internal/pkg/batch"
	"github.com/openshift/oc-mirror/v2/internal/pkg/config"
	"github.com/openshift/oc-mirror/v2/internal/pkg/errcode"
	"github.com/openshift/oc-mirror/v2/internal/pkg/imagebuilder"
	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/openshift/oc-mirror/v2/internal/pkg/mirror"
	"github.com/openshift/oc-mirror/v2/internal/pkg/skipped"
	"github.com/openshift/oc-mirror/v2/internal/pkg/version"
)

func TestExcludeSkippedImagesRestoresAvailableOperandPlatforms(t *testing.T) {
	for _, hasFilters := range []bool{false, true} {
		name := "without existing filters"
		if hasFilters {
			name = "with original requested filters"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			available := []v2alpha1.InstancePlatformFilter{{OS: "linux", Architecture: "amd64"}}
			records := map[string][]v2alpha1.InstancePlatformFilter{
				"fully-skipped":      nil,
				"partially-mirrored": available,
			}
			require.NoError(t, skipped.WriteOperandPlatforms(dir, records))
			schema := v2alpha1.CollectorSchema{
				AllImages: []v2alpha1.CopyImageSchema{
					{Origin: "fully-skipped", Type: v2alpha1.TypeOperatorRelatedImage},
					{Origin: "partially-mirrored", Type: v2alpha1.TypeOperatorRelatedImage},
					{Origin: "bundle", Type: v2alpha1.TypeOperatorBundle},
				},
				TotalOperatorImages: 3,
			}
			if hasFilters {
				schema.PlatformFilters = map[string][]v2alpha1.InstancePlatformFilter{
					"partially-mirrored": {{OS: "linux", Architecture: "amd64"}, {OS: "linux", Architecture: "arm64"}},
				}
			}
			executor := &ExecutorSchema{
				Log:  clog.New("trace"),
				Opts: &mirror.CopyOptions{Global: &mirror.GlobalOptions{WorkingDir: dir}},
			}
			require.NoError(t, executor.excludeSkippedImages(&schema))
			assert.Len(t, schema.AllImages, 2)
			assert.Equal(t, "partially-mirrored", schema.AllImages[0].Origin)
			assert.Equal(t, 2, schema.TotalOperatorImages)
			assert.Equal(t, available, schema.PlatformFilters["partially-mirrored"])
		})
	}
}

// TestExecutorMirroring - test both mirrorToDisk
// and diskToMirror, using mocks
func TestExecutorMirroring(t *testing.T) {
	testFolder := t.TempDir()
	defer os.Remove("../../pkg/cli/registry.log")

	workDir := filepath.Join(testFolder, "tests")
	// copy tests/hold-test-fake to working-dir
	err := copy.Copy(consts.TestFolder+"working-dir-fake", workDir)
	if err != nil {
		t.Fatalf("should not fail to copy: %v", err)
	}
	log := clog.New("trace")

	global := &mirror.GlobalOptions{
		SecurePolicy: false,
		Force:        true,
		WorkingDir:   workDir,
	}
	_, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := mirror.RetryFlags()

	// storage cache for test
	regCfg, err := setupRegForTest(testFolder)
	if err != nil {
		t.Errorf("storage cache error: %v ", err)
	}
	reg, err := registry.NewRegistry(context.Background(), regCfg)
	if err != nil {
		t.Errorf("storage cache error: %v ", err)
	}

	cr := MockClusterResources{}
	opts := &mirror.CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Dev:                 false,
		Mode:                mirror.MirrorToDisk,
		Destination:         workDir,
		LocalStorageFQDN:    regCfg.HTTP.Addr,
	}
	// read the ImageSetConfiguration
	res, err := config.ReadConfig(opts.Global.ConfigPath, v2alpha1.ImageSetConfigurationKind)
	if err != nil {
		log.Error("imagesetconfig %v ", err)
	}
	var cfg v2alpha1.ImageSetConfiguration
	if res == nil {
		cfg = v2alpha1.ImageSetConfiguration{}
	} else {
		cfg = res.(v2alpha1.ImageSetConfiguration)
		log.Debug("imagesetconfig : %v", cfg)
	}

	nie := NormalStorageInterruptError{}
	nie.Is(fmt.Errorf("interrupt error"))

	t.Run("Testing Executor : mirrorToDisk should pass", func(t *testing.T) {
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		archiver := MockArchiver{opts.Destination}

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			MirrorArchiver:      archiver,
			LocalStorageService: *reg,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
			ClusterResources:    cr,
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		ex.Opts.Mode = mirror.MirrorToDisk
		err := ex.Run(res, []string{consts.FileProtocol + testFolder})
		if err != nil {
			log.Error(" %v ", err)
			t.Fatalf("should not fail")
		}
	})

	t.Run("Testing Executor : mirrorToDisk --dry-run should pass", func(t *testing.T) {
		opts.IsDryRun = true

		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		archiver := MockArchiver{opts.Destination}

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			MirrorArchiver:      archiver,
			Mirror:              Mirror{},
			LocalStorageService: *reg,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
			ClusterResources:    cr,
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		ex.Opts.Mode = mirror.MirrorToDisk
		err := ex.Run(res, []string{consts.FileProtocol + testFolder})
		if err != nil {
			log.Error(" %v ", err)
			t.Fatalf("should not fail")
		}
		opts.IsDryRun = false
	})

	t.Run("Testing Executor : diskToMirror --dry-run should pass", func(t *testing.T) {
		opts.IsDryRun = true
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		archiver := MockMirrorUnArchiver{}
		cr := MockClusterResources{}
		cfg.Mirror.Platform.Graph = true

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			Mirror:              Mirror{},
			MirrorUnArchiver:    archiver,
			LocalStorageService: *reg,
			ClusterResources:    cr,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		ex.Opts.Mode = mirror.DiskToMirror
		err := ex.Run(res, []string{consts.DockerProtocol + "test/test"})
		if err != nil {
			log.Error(" %v ", err)
			t.Fatalf("should not fail")
		}
		opts.IsDryRun = false
	})

	t.Run("Testing Executor : diskToMirror should pass", func(t *testing.T) {
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		archiver := MockMirrorUnArchiver{}
		cr := MockClusterResources{}
		cfg.Mirror.Platform.Graph = true

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			Mirror:              Mirror{},
			MirrorUnArchiver:    archiver,
			LocalStorageService: *reg,
			ClusterResources:    cr,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		ex.Opts.Mode = mirror.DiskToMirror
		err := ex.Run(res, []string{consts.DockerProtocol + "test/test"})
		if err != nil {
			log.Error(" %v ", err)
			t.Fatalf("should not fail")
		}
	})

	t.Run("Testing Executor : diskToMirror should fail", func(t *testing.T) {
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		archiver := MockMirrorUnArchiver{Fail: true}
		cr := MockClusterResources{}
		cfg.Mirror.Platform.Graph = true

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			Mirror:              Mirror{},
			MirrorUnArchiver:    archiver,
			LocalStorageService: *reg,
			ClusterResources:    cr,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		ex.Opts.Mode = mirror.DiskToMirror
		err := ex.Run(res, []string{consts.DockerProtocol + "test/test"})
		if err == nil {
			t.Fatalf("should fail")
		}
	})
}

func TestRunMirrorToMirror(t *testing.T) {
	testFolder := t.TempDir()
	defer os.Remove("../../pkg/cli/registry.log")

	workDir := filepath.Join(testFolder, "tests")
	// copy tests/hold-test-fake to working-dir
	err := copy.Copy(consts.TestFolder+"working-dir-fake", workDir)
	if err != nil {
		t.Fatalf("should not fail to copy: %v", err)
	}
	log := clog.New("trace")

	global := &mirror.GlobalOptions{
		SecurePolicy: false,
		Force:        true,
		WorkingDir:   workDir,
	}
	_, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := mirror.RetryFlags()

	// storage cache for test
	regCfg, err := setupRegForTest(testFolder)
	if err != nil {
		t.Errorf("storage cache error: %v ", err)
	}
	reg, err := registry.NewRegistry(context.Background(), regCfg)
	if err != nil {
		t.Errorf("storage cache error: %v ", err)
	}

	opts := &mirror.CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Dev:                 false,
		Mode:                mirror.MirrorToMirror,
		Destination:         consts.DockerProtocol + "test",
		LocalStorageFQDN:    regCfg.HTTP.Addr,
	}

	// read the ImageSetConfiguration
	res, err := config.ReadConfig(opts.Global.ConfigPath, v2alpha1.ImageSetConfigurationKind)
	if err != nil {
		log.Error("imagesetconfig %v ", err)
	}
	var cfg v2alpha1.ImageSetConfiguration
	if res == nil {
		cfg = v2alpha1.ImageSetConfiguration{}
	} else {
		cfg = res.(v2alpha1.ImageSetConfiguration)
		log.Debug("imagesetconfig : %v", cfg)
	}

	log.Debug("imagesetconfig : %v", cfg)

	nie := NormalStorageInterruptError{}
	nie.Is(fmt.Errorf("interrupt error"))

	t.Run("Testing Executor : mirrorToMirror should pass", func(t *testing.T) {
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		cr := MockClusterResources{}

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Mirror:              Mirror{},
			Batch:               batch,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
			ClusterResources:    cr,
			LocalStorageService: *reg,
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		err := ex.Run(res, []string{consts.DockerProtocol + "test"})
		if err != nil {
			log.Error(" %v ", err)
			t.Fatalf("should not fail")
		}
	})

	t.Run("Testing Executor : mirrorToMirror --dry-run should pass", func(t *testing.T) {
		opts.IsDryRun = true
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: false}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		cr := MockClusterResources{}

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
			ClusterResources:    cr,
			LocalStorageService: *reg,
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		err := ex.Run(res, []string{consts.DockerProtocol + "test"})
		if err != nil {
			log.Error(" %v ", err)
			t.Fatalf("should not fail")
		}
		opts.IsDryRun = false
	})

	t.Run("Testing Executor : mirrorToMirror --dry-run - failing collector: should fail", func(t *testing.T) {
		opts.IsDryRun = true
		collector := &Collector{Log: log, Config: cfg, Opts: *opts, Fail: true}
		batch := &Batch{Log: log, Config: cfg, Opts: *opts}
		cr := MockClusterResources{}

		ex := &ExecutorSchema{
			Log:                 log,
			Config:              cfg,
			Opts:                opts,
			Operator:            collector,
			Release:             collector,
			AdditionalImages:    collector,
			HelmCollector:       collector,
			Batch:               batch,
			MakeDir:             MakeDir{},
			LogsDir:             "/tmp/",
			ClusterResources:    cr,
			LocalStorageService: *reg,
		}

		res := &cobra.Command{}
		res.SetContext(context.Background())
		res.SilenceUsage = true
		err := ex.Run(res, []string{consts.DockerProtocol + "test"})
		assert.Error(t, err)
		opts.IsDryRun = false
	})
}

// TestNewMirrorCommand this covers both NewMirrorCmd and NewPrepareCommand
// we ignore any return values - we are only intersted in code coverage
func TestExecutorNewMirrorCommand(t *testing.T) {
	t.Run("Testing Executor : new mirror command should pass", func(t *testing.T) {
		log := clog.New("trace")
		NewMirrorCmd(log)
	})
}

func TestExecutorVersionFlag(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"--version", "--v2"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd := NewMirrorCmd(clog.New("info"))
			require.Equal(t, version.Get().GitVersion, cmd.Version)

			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			cmd.SetArgs(args)

			require.NoError(t, cmd.Execute())
			require.Equal(t, fmt.Sprintf("%s version %s\n", cmd.Name(), version.Get().GitVersion), output.String())
		})
	}
}

func TestRemoveOciArtifactsFlag(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "disabled by default", args: []string{"docker://localhost:6000"}},
		{name: "bare flag before destination", args: []string{"--remove-oci-artifacts", "docker://localhost:6000"}, want: "all"},
		{name: "explicit all", args: []string{"--remove-oci-artifacts=all", "docker://localhost:6000"}, want: "all"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := NewMirrorCmd(clog.New("error"))
			require.NoError(t, cmd.ParseFlags(test.args))
			value, err := cmd.Flags().GetString("remove-oci-artifacts")
			require.NoError(t, err)
			require.Equal(t, test.want, value)
			require.Equal(t, []string{"docker://localhost:6000"}, cmd.Flags().Args(), "the bare string flag must not consume the destination")
		})
	}
}

func TestExecutorValidate(t *testing.T) {
	t.Run("Testing Executor : ParallelLayerImages = 5, validate should pass", func(t *testing.T) {
		log := new(LogMock)

		global := &mirror.GlobalOptions{
			SecurePolicy: false,
		}

		_, sharedOpts := mirror.SharedImageFlags()
		_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
		_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
		_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
		_, retryOpts := mirror.RetryFlags()

		opts := &mirror.CopyOptions{
			Global:              global,
			DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
			SrcImage:            srcOpts,
			DestImage:           destOpts,
			RetryOpts:           retryOpts,
			Dev:                 false,
		}
		opts.Global.ConfigPath = "test"

		ex := &ExecutorSchema{
			Log:     log,
			Opts:    opts,
			LogsDir: "/tmp/",
		}
		opts.Global.LogLevel = "info"
		opts.Global.ConfigPath = "test"
		opts.Global.From = "" // reset
		opts.ParallelLayerImages = 5
		opts.ParallelImages = 5
		opts.Global.WorkingDir = consts.FileProtocol + "test"
		assert.NoError(t, ex.Validate([]string{consts.DockerProtocol + "test"}))
		log.AssertNotCalled(t, "Warn", mock.Anything)

		// check that since is a valid date
		opts.Global.ConfigPath = "test"
		opts.Global.From = ""
		opts.Global.WorkingDir = ""
		opts.Global.SinceString = "2024-01-01"
		assert.NoError(t, ex.Validate([]string{consts.FileProtocol + "test"}))

		// should be able to run mirror-to-mirror with a specific workingDir (--workspace)
		opts.Global.ConfigPath = "test"
		opts.Global.From = "" // reset
		opts.Global.WorkingDir = consts.FileProtocol + "test"
		assert.NoError(t, ex.Validate([]string{consts.DockerProtocol + "test"}))
	})

	t.Run("Testing Executor : validate should fail", func(t *testing.T) {
		log := clog.New("trace")

		global := &mirror.GlobalOptions{
			SecurePolicy: false,
		}

		_, sharedOpts := mirror.SharedImageFlags()
		_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
		_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
		_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
		_, retryOpts := mirror.RetryFlags()

		opts := &mirror.CopyOptions{
			Global:              global,
			DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
			SrcImage:            srcOpts,
			DestImage:           destOpts,
			RetryOpts:           retryOpts,
			Dev:                 false,
		}
		opts.Global.ConfigPath = "test"
		opts.Global.LogLevel = "info"

		ex := &ExecutorSchema{
			Log:     log,
			Opts:    opts,
			LogsDir: "/tmp/",
		}

		// check ParallelImages
		opts.ParallelImages = 11
		err := ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "the flag parallel-images must be between the range 1 to 10")

		opts.ParallelImages = 0
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "the flag parallel-images must be between the range 1 to 10")

		// check ParallelLayerImages
		opts.ParallelImages = 5
		opts.ParallelLayerImages = 11
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "the flag parallel-layers must be between the range 1 to 10")

		opts.ParallelLayerImages = 0
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "the flag parallel-layers must be between the range 1 to 10")

		opts.ParallelImages = 5
		opts.ParallelLayerImages = 4

		// check for config path error
		opts.Global.ConfigPath = ""
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "use the --config flag it is mandatory")

		// check when using file protocol --from should not be used
		opts.Global.ConfigPath = "test"
		opts.Global.From = "test"
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "when destination is file://, mirrorToDisk workflow is assumed, and the --from argument is not needed")

		// check when using --from protocol must be of type file://
		opts.Global.ConfigPath = "test"
		opts.Global.From = "test"
		err = ex.Validate([]string{consts.DockerProtocol + "test"})
		assert.EqualError(t, err, "when --from is used, it must have file:// prefix")

		// check destination protocol
		opts.Global.ConfigPath = "test"
		opts.Global.From = ""
		err = ex.Validate([]string{"test"})
		assert.EqualError(t, err, "destination must have either file:// (mirror to disk) or docker:// (diskToMirror) protocol prefixes")

		// check error is returned when since is an invalid date
		opts.Global.ConfigPath = "test"
		opts.Global.From = ""
		opts.Global.SinceString = "224-44-01"
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "--since flag needs to be in format yyyy-MM-dd")

		// should not be able to use --workspace in mirror-to-disk workflow
		opts.Global.SinceString = "" // reset
		opts.Global.ConfigPath = "test"
		opts.Global.From = ""
		opts.Global.WorkingDir = consts.FileProtocol + "test"
		err = ex.Validate([]string{consts.FileProtocol + "test"})
		assert.EqualError(t, err, "when destination is file://, mirrorToDisk workflow is assumed, and the --workspace argument is not needed")

		// should not be able to use --workspace and --from together at the same time
		opts.Global.ConfigPath = "test"
		opts.Global.From = consts.FileProtocol + "abc"
		opts.Global.WorkingDir = consts.FileProtocol + "test"
		err = ex.Validate([]string{consts.DockerProtocol + "test"})
		assert.EqualError(t, err, "when destination is docker://, --from (assumes disk to mirror workflow) and --workspace (assumes mirror to mirror workflow) cannot be used together")

		// should not be able to run mirror-to-mirror  without specifying workspace
		opts.Global.ConfigPath = "test"
		opts.Global.From = ""       // reset
		opts.Global.WorkingDir = "" // reset
		err = ex.Validate([]string{consts.DockerProtocol + "test"})
		assert.EqualError(t, err, "when destination is docker://, either --from (assumes disk to mirror workflow) or --workspace (assumes mirror to mirror workflow) need to be provided")
	})
}

// TestExecutorComplete
func TestExecutorComplete(t *testing.T) {
	log := clog.New("trace")

	global := &mirror.GlobalOptions{
		SecurePolicy: false,
		CacheDir:     "/tmp/",
	}

	_, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	_, retryOpts := mirror.RetryFlags()

	opts := &mirror.CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Dev:                 false,
	}
	opts.Global.ConfigPath = consts.TestFolder + "isc.yaml"

	ex := &ExecutorSchema{
		Log:     log,
		Opts:    opts,
		MakeDir: MakeDir{},
		LogsDir: "/tmp/",
	}

	t.Run("Testing Executor : complete should fail", func(t *testing.T) {
		// docker protocol - disk to mirror
		testFolder := t.TempDir()
		ex.Opts.Global.From = consts.FileProtocol + testFolder
		err := ex.Complete([]string{consts.DockerProtocol + "tmp/test"})
		assert.ErrorContains(t, err, "no tar archives matching")
	})

	t.Run("Testing Executor : complete should pass", func(t *testing.T) {
		// file protocol
		err := ex.Complete([]string{"file:///tmp/test"})
		assert.NoError(t, err, "should pass with file protocol")

		testFolder := t.TempDir()

		// docker protocol - mirror to mirror
		ex.Opts.Global.From = ""
		ex.Opts.Global.WorkingDir = consts.FileProtocol + testFolder
		err = ex.Complete([]string{consts.DockerProtocol + "tmp/test"})
		assert.NoError(t, err, "should pass with docker protocol - m2m")
		assert.Equal(t, filepath.Join(testFolder, workingDir), ex.Opts.Global.WorkingDir)

		// mirrorToDisk - using since
		ex.Opts.Global.From = consts.FileProtocol + testFolder
		ex.Opts.Global.WorkingDir = ""
		ex.Opts.Global.SinceString = "2024-01-01"
		err = ex.Complete([]string{"file:///tmp/test"})
		assert.NoError(t, err, "should pass m2d with --since")
		expectedSince, err := time.Parse(time.DateOnly, "2024-01-01")
		assert.NoError(t, err, "should parse time")
		assert.Equal(t, expectedSince, ex.Opts.Global.Since)

		ex.Opts.Global.SinceString = "12345"
		assert.Error(t, ex.Complete([]string{"file:///tmp/test"}))

		err = folder.RemoveFolders("../../pkg/cli/test", "../../pkg/cli/tmp", "../../pkg/cli/working-dir")
		assert.NoError(t, err)
	})

	t.Run("Testing Executor : complete m2d with --dry-run keeps past archives", func(t *testing.T) {
		dest := t.TempDir()
		pastArchive := filepath.Join(dest, "mirror_000001.tar")
		assert.NoError(t, os.WriteFile(pastArchive, []byte("tar"), 0o600))
		ex.Opts.Global.From = ""
		ex.Opts.Global.WorkingDir = ""
		ex.Opts.Global.SinceString = ""
		ex.Opts.IsDryRun = true
		defer func() { ex.Opts.IsDryRun = false }()

		assert.NoError(t, ex.Complete([]string{consts.FileProtocol + dest}))
		content, err := os.ReadFile(pastArchive)
		assert.NoError(t, err, "a dry run must not delete the archives of a previous run")
		assert.Equal(t, []byte("tar"), content)
	})

	t.Run("Testing Executor : complete m2d without --dry-run removes past archives", func(t *testing.T) {
		dest := t.TempDir()
		pastArchive := filepath.Join(dest, "mirror_000001.tar")
		assert.NoError(t, os.WriteFile(pastArchive, []byte("tar"), 0o600))
		ex.Opts.Global.From = ""
		ex.Opts.Global.WorkingDir = ""
		ex.Opts.Global.SinceString = ""

		assert.NoError(t, ex.Complete([]string{consts.FileProtocol + dest}))
		assert.NoFileExists(t, pastArchive)
	})
}

// TestExecutorLocalStorage
func TestExecutorSetupLocalStorage(t *testing.T) {
	t.Run("Testing Executor : setup local storage should pass", func(t *testing.T) {
		log := clog.New("trace")

		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			Port:         7777,
		}

		_, sharedOpts := mirror.SharedImageFlags()
		_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
		_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
		_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
		_, retryOpts := mirror.RetryFlags()

		opts := &mirror.CopyOptions{
			Global:              global,
			DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
			SrcImage:            srcOpts,
			DestImage:           destOpts,
			RetryOpts:           retryOpts,
			Dev:                 false,
		}

		ex := &ExecutorSchema{
			Log:              log,
			Opts:             opts,
			LocalStorageDisk: consts.TestFolder + "cache-fake",
			MakeDir:          MockMakeDir{},
			LogsDir:          "/tmp/",
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		err := ex.setupLocalStorage(ctx)
		if err != nil {
			t.Fatalf("should not fail %v", err)
		}
	})
}

func TestExecutorSetupLocalRegistryConfig(t *testing.T) {
	// The local storage registry is only consumed in-process, so it is expected to
	// stay on the loopback interface: an empty or wildcard bind host would put it on
	// every interface instead.
	t.Run("Testing Executor : local registry binds to loopback only", func(t *testing.T) {
		ex := &ExecutorSchema{
			Log:              clog.New("trace"),
			Opts:             &mirror.CopyOptions{Global: &mirror.GlobalOptions{Port: 7777}},
			LocalStorageDisk: consts.TestFolder + "cache-fake",
		}

		cfg, err := ex.setupLocalRegistryConfig()
		assert.NoError(t, err)

		host, port, err := net.SplitHostPort(cfg.HTTP.Addr)
		assert.NoError(t, err)
		assert.Equal(t, "7777", port)
		assert.Equal(t, localStorageHost, host)

		ip := net.ParseIP(host)
		assert.NotNil(t, ip, "bind host should be a literal IP, not a name that could resolve off-loopback")
		assert.True(t, ip.IsLoopback(), "local storage registry should bind a loopback address, got %q", host)
	})
}

func TestExecutorEnvironmentSetup(t *testing.T) {
	const logLevel string = "debug"

	// Save and later restore the cache env value.
	oldValue, isEnvSet := os.LookupEnv(cacheEnvVar)
	t.Cleanup(func() {
		if !isEnvSet {
			err := os.Unsetenv(cacheEnvVar)
			assert.NoError(t, err)
		} else {
			err := os.Setenv(cacheEnvVar, oldValue)
			assert.NoError(t, err)
		}
	})
	// This allows us to assume that the cache env var is unset in the following test cases.
	err := os.Unsetenv(cacheEnvVar)
	assert.NoError(t, err)

	t.Run("should fail when working dir does not start with file:// protocol", func(t *testing.T) {
		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   workingDir,
			LogLevel:     logLevel,
		}

		ex := &ExecutorSchema{
			Log:     clog.New("trace"),
			Opts:    &mirror.CopyOptions{Global: global},
			MakeDir: MockMakeDir{},
		}
		err := ex.setupEnvironment()
		assert.ErrorIs(t, err, errWrongWorkingDirProtocol)
	})

	t.Run("should fail when both env var and command line arg are set", func(t *testing.T) {
		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   fmt.Sprintf("file://%s", workingDir),
			CacheDir:     workingDir,
			LogLevel:     logLevel,
		}

		ex := &ExecutorSchema{
			Log:     clog.New("trace"),
			Opts:    &mirror.CopyOptions{Global: global},
			MakeDir: MockMakeDir{},
		}
		err := os.Setenv(cacheEnvVar, "working-dir")
		assert.NoError(t, err, "should set cache env var")
		t.Cleanup(func() { os.Unsetenv(cacheEnvVar) })
		err = ex.setupEnvironment()
		assert.ErrorIs(t, err, errConflictingCacheValues)
	})

	t.Run("should fail when log level is not valid", func(t *testing.T) {
		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   fmt.Sprintf("file://%s", workingDir),
			LogLevel:     "quiet",
		}

		ex := &ExecutorSchema{
			Log:     clog.New("trace"),
			Opts:    &mirror.CopyOptions{Global: global},
			MakeDir: MockMakeDir{},
		}
		err := ex.setupEnvironment()
		assert.ErrorIs(t, err, errInvalidLogLevel)
	})

	t.Run("should set default cache dir value", func(t *testing.T) {
		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   fmt.Sprintf("file://%s", workingDir),
			LogLevel:     logLevel,
		}

		ex := &ExecutorSchema{
			Log:     clog.New("trace"),
			Opts:    &mirror.CopyOptions{Global: global},
			MakeDir: MockMakeDir{},
		}
		err := ex.setupEnvironment()
		assert.NoError(t, err)
		assert.Equal(t, ex.Log.GetLevel(), logLevel)
		assert.NotEmpty(t, ex.Opts.Global.CacheDir, "default cache should be set")
	})

	t.Run("should use cache dir from env var when set", func(t *testing.T) {
		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   fmt.Sprintf("file://%s", workingDir),
			LogLevel:     "debug",
		}

		ex := &ExecutorSchema{
			Log:     clog.New("trace"),
			Opts:    &mirror.CopyOptions{Global: global},
			MakeDir: MockMakeDir{},
		}
		err := os.Setenv(cacheEnvVar, "working-dir")
		assert.NoError(t, err, "should set cache env var")
		t.Cleanup(func() { os.Unsetenv(cacheEnvVar) })
		err = ex.setupEnvironment()
		assert.NoError(t, err)
		assert.Equal(t, ex.Log.GetLevel(), "debug")
		assert.Equal(t, ex.Opts.Global.CacheDir, "working-dir")
	})
}

// TestExecutorSetupWorkingDir
func TestExecutorSetupWorkingDir(t *testing.T) {
	workingDir := t.TempDir()
	t.Run("Testing Executor : setup working dir should pass", func(t *testing.T) {
		log := clog.New("trace")

		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   workingDir,
		}

		opts := &mirror.CopyOptions{
			Global: global,
		}

		mkdir := MockMakeDir{}

		ex := &ExecutorSchema{
			Log:     log,
			Opts:    opts,
			MakeDir: mkdir,
		}

		err := ex.setupWorkingDir()
		if err != nil {
			t.Fatalf("should not fail")
		}

		ex.MakeDir = MockMakeDir{Fail: true, Dir: ""}
		err = ex.setupWorkingDir()
		assert.Equal(t, "forced mkdir working-dir error", err.Error())

		ex.MakeDir = MockMakeDir{Fail: true, Dir: signaturesDir}
		err = ex.setupWorkingDir()
		assert.Equal(t, "forced mkdir signatures error", err.Error())

		ex.MakeDir = MockMakeDir{Fail: true, Dir: releaseImageDir}
		err = ex.setupWorkingDir()
		assert.Equal(t, "forced mkdir release-images error", err.Error())

		ex.MakeDir = MockMakeDir{Fail: true, Dir: releaseImageExtractDir}
		err = ex.setupWorkingDir()
		assert.Equal(t, "forced mkdir hold-release error", err.Error())
	})
}

// TestExecutorSetupLogsLevelAndDir
func TestExecutorSetupLogsLevelAndDir(t *testing.T) {
	t.Run("Testing Executor : setup logs level and dir should pass", func(t *testing.T) {
		tmpDir := t.TempDir()
		log := clog.New("trace")

		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			WorkingDir:   tmpDir,
		}

		opts := &mirror.CopyOptions{
			Global: global,
		}

		ex := &ExecutorSchema{
			Log:        log,
			LogsDir:    tmpDir,
			Opts:       opts,
			MakeDir:    MakeDir{},
			WorkingDir: tmpDir,
		}

		err := ex.setupLogsLevelAndDir()
		if err != nil {
			t.Fatalf("should not fail")
		}

		ex.MakeDir = MockMakeDir{Fail: true, Dir: "logs"}
		err = ex.setupLogsLevelAndDir()
		assert.Equal(t, "forced mkdir logs error", err.Error())
	})
}

// TestExecutorCollectAll
func TestExecutorCollectAll(t *testing.T) {
	t.Run("Testing Executor : collect all", func(t *testing.T) {
		log := clog.New("trace")
		global := &mirror.GlobalOptions{
			SecurePolicy: false,
			Force:        true,
		}

		_, sharedOpts := mirror.SharedImageFlags()
		_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
		_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
		_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
		_, retryOpts := mirror.RetryFlags()

		opts := &mirror.CopyOptions{
			Global:              global,
			DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
			SrcImage:            srcOpts,
			DestImage:           destOpts,
			RetryOpts:           retryOpts,
			Dev:                 false,
			Mode:                mirror.MirrorToDisk,
		}

		// read the ImageSetConfiguration
		cfg, _ := config.ReadConfig(consts.TestFolder+"isc.yaml", v2alpha1.ImageSetConfigurationKind)
		failCollector := &Collector{Log: log, Config: cfg.(v2alpha1.ImageSetConfiguration), Opts: *opts, Fail: true}
		collector := &Collector{Log: log, Config: cfg.(v2alpha1.ImageSetConfiguration), Opts: *opts, Fail: false}

		mkdir := MockMakeDir{}

		t.Run("should fail if release collection fails", func(t *testing.T) {
			ex := &ExecutorSchema{
				Log:              log,
				LogsDir:          "/tmp/",
				Opts:             opts,
				MakeDir:          mkdir,
				Operator:         collector,
				Release:          failCollector,
				AdditionalImages: collector,
			}
			// force release error
			_, err := ex.CollectAll(context.Background())
			assert.Equal(t, "collection error: forced error release collector", err.Error())
		})
		t.Run("should fail if operator collection fails", func(t *testing.T) {
			ex := &ExecutorSchema{
				Log:              log,
				LogsDir:          "/tmp/",
				Opts:             opts,
				MakeDir:          mkdir,
				Operator:         failCollector,
				Release:          collector,
				AdditionalImages: collector,
				HelmCollector:    collector,
			}

			// force operator error
			_, err := ex.CollectAll(context.Background())
			assert.Equal(t, "collection error: forced error operator collector", err.Error())
		})
		t.Run("should fail if additional images collection fails", func(t *testing.T) {
			ex := &ExecutorSchema{
				Log:              log,
				LogsDir:          "/tmp/",
				Opts:             opts,
				MakeDir:          mkdir,
				Operator:         collector,
				Release:          collector,
				AdditionalImages: failCollector,
				HelmCollector:    collector,
			}

			// force additionalImages error
			_, err := ex.CollectAll(context.Background())
			assert.Equal(t, "collection error: forced error additionalImages collector", err.Error())
		})
		t.Run("should fail if helm collection fails", func(t *testing.T) {
			ex := &ExecutorSchema{
				Log:              log,
				LogsDir:          "/tmp/",
				Opts:             opts,
				MakeDir:          mkdir,
				Operator:         collector,
				Release:          collector,
				AdditionalImages: collector,
				HelmCollector:    failCollector,
			}

			// force additionalImages error
			_, err := ex.CollectAll(context.Background())
			assert.Equal(t, "collection error: forced error helm collector", err.Error())
		})
	})
}

func TestExcludeImages(t *testing.T) {
	allCollectedImages := []v2alpha1.CopyImageSchema{
		{Source: consts.DockerProtocol + "registry/name/namespace/sometestimage-a@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: consts.DockerProtocol + "registry/name/namespace/sometestimage-a@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testa"},
		{Source: consts.DockerProtocol + "registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: consts.DockerProtocol + "registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testb"},
		{Source: consts.DockerProtocol + "registry/name/namespace/sometestimage-c@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: consts.DockerProtocol + "registry/name/namespace/sometestimage-c@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testc"},
		{Source: consts.DockerProtocol + "registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: "docker://registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testd"},
		{Source: "docker://registry/name/namespace/sometestimage-e@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: "docker://registry/name/namespace/sometestimage-e@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:teste"},
		{Source: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testf"},
	}
	type testCase struct {
		caseName        string
		collectedImages []v2alpha1.CopyImageSchema
		blockedImages   []v2alpha1.BlockedImage
		expectedImages  []v2alpha1.CopyImageSchema
	}

	testCases := []testCase{
		{
			caseName:        "empty blocked images should pass",
			collectedImages: allCollectedImages,
			blockedImages:   []v2alpha1.BlockedImage{},
			expectedImages:  allCollectedImages,
		},
		{
			caseName:        "non matching blocked images should pass",
			collectedImages: allCollectedImages,
			blockedImages: []v2alpha1.BlockedImage{
				{
					Name: "registry/name/namespace/sometestimage-z@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea",
				},
			},
			expectedImages: allCollectedImages,
		},
		{
			caseName:        "matching blocked images should pass",
			collectedImages: allCollectedImages,
			blockedImages: []v2alpha1.BlockedImage{
				{
					Name: "registry/name/namespace/sometestimage-a@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea",
				},
				{
					Name: "registry/name/namespace/sometestimage-c@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea",
				},
				{
					Name: "registry/name/namespace/sometestimage-e@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea",
				},
			},
			expectedImages: []v2alpha1.CopyImageSchema{
				{Source: "docker://registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: "docker://registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testb"},
				{Source: "docker://registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: "docker://registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testd"},
				{Source: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Origin: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:testf"},
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.caseName, func(t *testing.T) {
			actualCollected := excludeImages(tc.collectedImages, tc.blockedImages)
			assert.ElementsMatch(t, tc.expectedImages, actualCollected)
		})
	}
}

func TestExecutorCheckRegistryAccess(t *testing.T) {
	const validRegistry = "localhost:5000"
	testFolder := t.TempDir()
	regCfg, err := setupRegForTest(testFolder)
	assert.NoError(t, err, "failed to parse local registry config")
	reg, err := registry.NewRegistry(context.Background(), regCfg)
	assert.NoError(t, err, "failed to create local registry service")
	global := &mirror.GlobalOptions{
		SecurePolicy: false,
		Force:        true,
		WorkingDir:   filepath.Join(testFolder, "tests"),
	}
	fsShared, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	fsDest, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")
	opts := &mirror.CopyOptions{
		Global:    global,
		DestImage: destOpts,
	}
	ex := &ExecutorSchema{
		Log:                 clog.New("debug"),
		LocalStorageService: *reg,
		Opts:                opts,
	}

	go ex.startLocalRegistry()
	// Make sure registry has started up
	time.Sleep(5 * time.Second)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ex.stopLocalRegistry(ctx)
	})

	t.Run("checkRegistryAccess should fail when", func(t *testing.T) {
		t.Run("cannot resolve registry hostname", func(t *testing.T) {
			const invalidRegistry = "invalid-registry-url.io"
			err := ex.checkRegistryAccess(context.TODO(), invalidRegistry)
			assert.ErrorContains(t, err, "no such host")
		})
		t.Run("registry is not accessible", func(t *testing.T) {
			const invalidRegistry = "localhost:9999"
			err := ex.checkRegistryAccess(context.TODO(), invalidRegistry)
			assert.ErrorContains(t, err, "connect: connection refused")
		})
		t.Run("http registry but tls-verify=true", func(t *testing.T) {
			err := ex.checkRegistryAccess(context.TODO(), validRegistry)
			assert.ErrorContains(t, err, "http: server gave HTTP response to HTTPS client")
		})
		t.Run("invalid creds", func(t *testing.T) {
			err := fsShared.Set("authfile", "/tmp/invalid-creds.json")
			assert.NoError(t, err, "should set flag")
			t.Cleanup(func() { _ = fsShared.Set("authfile", "") })
			err = ex.checkRegistryAccess(context.TODO(), "quay.io/redhat")
			assert.ErrorContains(t, err, "unable to retrieve auth token: invalid username/password: unauthorized")
		})
	})

	t.Run("checkRegistryAccess should succeed", func(t *testing.T) {
		t.Run("against local http registry when tls-verify=false ", func(t *testing.T) {
			err := fsDest.Set("dest-tls-verify", "false")
			assert.NoError(t, err, "should set flag")
			t.Cleanup(func() { _ = fsDest.Set("dest-tls-verify", "") })
			err = ex.checkRegistryAccess(context.TODO(), validRegistry)
			assert.NoError(t, err)
		})
		// TODO: add HTTPS and cert tests
	})
}

// setup mocks

type Mirror struct {
	Fail bool
}

// for this test scenario we only need to mock
// ReleaseImageCollector, OperatorImageCollector and Batchr
type Collector struct {
	Log    clog.PluggableLoggerInterface
	Config v2alpha1.ImageSetConfiguration
	Opts   mirror.CopyOptions
	Fail   bool
	Name   string
}

type Batch struct {
	Log    clog.PluggableLoggerInterface
	Config v2alpha1.ImageSetConfiguration
	Opts   mirror.CopyOptions
	Fail   bool
}

type Diff struct {
	Log    clog.PluggableLoggerInterface
	Config v2alpha1.ImageSetConfiguration
	Opts   mirror.CopyOptions
	Mirror Mirror
	Fail   bool
}

type MockArchiver struct {
	destination string
}

type MockMirrorUnArchiver struct {
	Fail bool
}

type MockClusterResources struct{}

type MockMakeDir struct {
	Fail bool
	Dir  string
}

func (o MockMakeDir) makeDirAll(dir string, mode os.FileMode) error {
	if o.Fail && len(o.Dir) == 0 {
		return fmt.Errorf("forced mkdir working-dir error")
	}
	if o.Fail && strings.Contains(dir, o.Dir) {
		return fmt.Errorf("forced mkdir %s error", o.Dir)
	}
	return nil
}

func (o Mirror) Check(ctx context.Context, dest string, opts *mirror.CopyOptions, asCopySrc bool) (bool, error) {
	if !o.Fail {
		return true, nil
	} else {
		return false, fmt.Errorf("fake error from check")
	}
}

func (o Mirror) Run(context.Context, string, string, mirror.Mode, *mirror.CopyOptions) error {
	return nil
}

func (o MockMirrorUnArchiver) Unarchive() error {
	if o.Fail {
		return fmt.Errorf("forced unarchive error")
	}
	return nil
}

func (o MockClusterResources) IDMS_ITMSGenerator(allRelatedImages []v2alpha1.CopyImageSchema, forceRepositoryScope bool) error {
	return nil
}

func (o MockClusterResources) UpdateServiceGenerator(graphImage, releaseImage string) error {
	return nil
}

func (o MockClusterResources) CatalogSourceGenerator(allRelatedImages []v2alpha1.CopyImageSchema) error {
	return nil
}

func (o MockClusterResources) GenerateSignatureConfigMap(allRelatedImages []v2alpha1.CopyImageSchema) error {
	return nil
}

func (o MockClusterResources) ClusterCatalogGenerator(allRelatedImages []v2alpha1.CopyImageSchema) error {
	return nil
}

func (o Batch) Worker(ctx context.Context, collectorSchema v2alpha1.CollectorSchema, opts mirror.CopyOptions) (v2alpha1.CollectorSchema, error) {
	copiedImages := v2alpha1.CollectorSchema{
		AllImages:             []v2alpha1.CopyImageSchema{},
		TotalReleaseImages:    0,
		TotalOperatorImages:   0,
		TotalAdditionalImages: 0,
	}
	if o.Fail {
		return copiedImages, fmt.Errorf("forced error")
	}
	return collectorSchema, nil
}

func (o *Collector) OperatorImageCollector(ctx context.Context) (v2alpha1.CollectorSchema, error) {
	if o.Fail {
		return v2alpha1.CollectorSchema{}, fmt.Errorf("forced error operator collector")
	}
	test := []v2alpha1.CopyImageSchema{
		{Source: "docker://registry/name/namespace/sometestimage-a@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-c@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-e@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
	}
	return v2alpha1.CollectorSchema{AllImages: test}, nil
}

func (o *Collector) ReleaseImageCollector(ctx context.Context) (v2alpha1.CollectorSchema, error) {
	if o.Fail {
		return v2alpha1.CollectorSchema{}, fmt.Errorf("forced error release collector")
	}
	test := []v2alpha1.CopyImageSchema{
		{Source: "docker://registry/name/namespace/sometestimage-a@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-c@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-e@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
	}
	return v2alpha1.CollectorSchema{AllImages: test}, nil
}

func (o *Collector) GraphImage() (string, error) {
	return "localhost:5000/openshift/graph-image:latest", nil
}

func (o *Collector) ReleaseImage(ctx context.Context) (string, error) {
	return "quay.io/openshift-release-dev/ocp-release:4.13.10-x86_64", nil
}

func (o *Collector) AdditionalImagesCollector(ctx context.Context) (v2alpha1.CollectorSchema, error) {
	if o.Fail {
		return v2alpha1.CollectorSchema{}, fmt.Errorf("forced error additionalImages collector")
	}
	test := []v2alpha1.CopyImageSchema{
		{Source: "docker://registry/name/namespace/sometestimage-a@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-b@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-c@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-d@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-e@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
		{Source: "docker://registry/name/namespace/sometestimage-f@sha256:f30638f60452062aba36a26ee6c036feead2f03b28f2c47f2b0a991e41baebea", Destination: "oci:test"},
	}
	return v2alpha1.CollectorSchema{AllImages: test}, nil
}

func (o *Collector) HelmImageCollector(ctx context.Context) (v2alpha1.CollectorSchema, error) {
	if o.Fail {
		return v2alpha1.CollectorSchema{}, fmt.Errorf("forced error helm collector")
	}
	return v2alpha1.CollectorSchema{}, nil
}

func (o MockArchiver) BuildArchive(ctx context.Context, schema v2alpha1.CollectorSchema, onBlobsGathered func(), updateHistory bool) error {
	// return filepath.Join(o.destination, "mirror_000001.tar"), nil
	if onBlobsGathered != nil {
		onBlobsGathered()
	}
	return nil
}

func setupRegForTest(testFolder string) (*configuration.Configuration, error) {
	configYamlV01 := `
version: 0.1
log:
  accesslog:
    disabled: true
  level: error
  formatter: text
  fields:
    service: registry
storage:
  cache:
    blobdescriptor: inmemory
  filesystem:
    rootdirectory: %v
http:
  addr: :%d
  headers:
    X-Content-Type-Options: [nosniff]
health:
  storagedriver:
    enabled: false
`
	port := 5000
	for {
		addr := fmt.Sprintf("localhost:%d", port)
		conn, err := net.Dial("tcp", addr)
		if err == nil {
			conn.Close()
			port++
		} else {
			break
		}
	}
	configYamlV01 = fmt.Sprintf(configYamlV01, testFolder, port)
	config, err := configuration.Parse(bytes.NewReader([]byte(configYamlV01)))
	if err != nil {
		return &configuration.Configuration{}, fmt.Errorf("error parsing local storage configuration : %v %s", err, configYamlV01)
	}
	return config, nil
}

type LogMock struct {
	level string
	mock.Mock
}

func (l *LogMock) Error(msg string, val ...interface{}) {}
func (l *LogMock) Info(msg string, val ...interface{})  {}
func (l *LogMock) Debug(msg string, val ...interface{}) {}
func (l *LogMock) Trace(msg string, val ...interface{}) {}
func (l *LogMock) Warn(msg string, val ...interface{}) {
	l.Called(msg, val)
	// l.MethodCalled()
}
func (l *LogMock) Level(level string) { l.level = level }
func (l *LogMock) GetLevel() string   { return l.level }

func TestMergePlatformFilters(t *testing.T) {
	amd64 := v2alpha1.InstancePlatformFilter{OS: "linux", Architecture: "amd64"}
	arm64 := v2alpha1.InstancePlatformFilter{OS: "linux", Architecture: "arm64"}
	s390x := v2alpha1.InstancePlatformFilter{OS: "linux", Architecture: "s390x"}
	ppc64le := v2alpha1.InstancePlatformFilter{OS: "linux", Architecture: "ppc64le"}

	type pmap = map[string][]v2alpha1.InstancePlatformFilter
	tests := []struct {
		name     string
		dst      pmap
		src      pmap
		expected pmap
	}{
		{
			name:     "src key not in dst — added as-is",
			dst:      pmap{},
			src:      pmap{"img-a": {amd64}},
			expected: pmap{"img-a": {amd64}},
		},
		{
			name:     "dst key not in src — preserved unchanged",
			dst:      pmap{"img-a": {amd64}},
			src:      pmap{},
			expected: pmap{"img-a": {amd64}},
		},
		{
			name:     "shared key — platforms unioned, dst not overridden",
			dst:      pmap{"img-a": {amd64}},
			src:      pmap{"img-a": {arm64}},
			expected: pmap{"img-a": {amd64, arm64}},
		},
		{
			name: "shared key across multiple collectors — all platforms preserved",
			dst:  pmap{"img-a": {amd64}, "img-b": {s390x}},
			src:  pmap{"img-a": {arm64}, "img-c": {ppc64le}},
			expected: pmap{
				"img-a": {amd64, arm64},
				"img-b": {s390x},
				"img-c": {ppc64le},
			},
		},
		{
			name:     "duplicate platforms deduplicated",
			dst:      pmap{"img-a": {amd64}},
			src:      pmap{"img-a": {amd64, arm64}},
			expected: pmap{"img-a": {amd64, arm64}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mergePlatformFilters(tt.dst, tt.src)
			assert.Equal(t, tt.expected, tt.dst)
		})
	}
}

// OCPBUGS-148333: in mirror to disk, failures of operator, additional or helm images
// must not prevent the archive of the copied images; release failures still do.
func TestRunMirrorToDiskBatchErrors(t *testing.T) {
	regCfg, err := setupRegForTest(t.TempDir())
	require.NoError(t, err)
	reg, err := registry.NewRegistry(context.Background(), regCfg)
	require.NoError(t, err)

	archiveErr := errors.New("forced archive error")
	allTypes := typedCollector{
		release:    []v2alpha1.CopyImageSchema{testImage("release", v2alpha1.TypeOCPRelease)},
		operator:   []v2alpha1.CopyImageSchema{testCatalog(), testImage("operand", v2alpha1.TypeOperatorRelatedImage)},
		additional: []v2alpha1.CopyImageSchema{testImage("additional", v2alpha1.TypeGeneric)},
		helm:       []v2alpha1.CopyImageSchema{testImage("helm", v2alpha1.TypeHelmImage)},
	}
	// Release images are copied first: this one is copied before a release image fails.
	releaseContent := testImage("release-content", v2alpha1.TypeOCPReleaseContent)
	withReleaseContent := allTypes
	withReleaseContent.release = []v2alpha1.CopyImageSchema{releaseContent, testImage("release", v2alpha1.TypeOCPRelease)}
	rebuiltCatalog := "docker://localhost:55000/test/catalog:rebuilt"

	tests := []struct {
		name         string
		collector    typedCollector
		failing      []string
		unexpected   bool // the batch worker fails with an error that is not a BatchError
		archiveErr   error
		blockMetaDir bool
		wantArchived []string // destinations given to BuildArchive, nil when it must not run
		wantExitCode int      // exit code derived by cmd/oc-mirror, 0 for no error
		wantErr      []error  // errors that must be kept in the returned error
		wantHistory  bool     // the archive updates the history
	}{
		{
			name:         "no failure archives every image",
			collector:    allTypes,
			wantArchived: []string{testDest("release"), testDest("catalog"), testDest("operand"), testDest("additional"), testDest("helm"), rebuiltCatalog},
			wantHistory:  true,
		},
		{
			name:         "operator failure archives the copied images",
			collector:    allTypes,
			failing:      []string{"operand"},
			wantArchived: []string{testDest("release"), testDest("catalog"), testDest("additional"), testDest("helm"), rebuiltCatalog},
			wantExitCode: errcode.OperatorErr,
		},
		{
			name:         "additional image failure archives the copied images",
			collector:    allTypes,
			failing:      []string{"additional"},
			wantArchived: []string{testDest("release"), testDest("catalog"), testDest("operand"), testDest("helm"), rebuiltCatalog},
			wantExitCode: errcode.AdditionalImgErr,
		},
		{
			name:         "helm failure archives the copied images",
			collector:    allTypes,
			failing:      []string{"helm"},
			wantArchived: []string{testDest("release"), testDest("catalog"), testDest("operand"), testDest("additional"), rebuiltCatalog},
			wantExitCode: errcode.HelmErr,
		},
		{
			name:         "operator, additional and helm failures archive the copied images",
			collector:    allTypes,
			failing:      []string{"operand", "additional", "helm"},
			wantArchived: []string{testDest("release"), testDest("catalog"), rebuiltCatalog},
			wantExitCode: errcode.OperatorErr | errcode.AdditionalImgErr | errcode.HelmErr,
		},
		{
			name:         "release failure stops without archive",
			collector:    typedCollector{release: withReleaseContent.release},
			failing:      []string{"release"},
			wantExitCode: errcode.ReleaseErr,
		},
		{
			name:         "release failure with other image types stops without archive",
			collector:    withReleaseContent,
			failing:      []string{"release"},
			wantExitCode: errcode.ReleaseErr | errcode.OperatorErr | errcode.AdditionalImgErr | errcode.HelmErr,
		},
		{
			name:         "unexpected batch error stops without archive",
			collector:    allTypes,
			unexpected:   true,
			wantExitCode: errcode.GenericErr,
		},
		{
			name:         "no copied image stops without archive",
			collector:    typedCollector{additional: allTypes.additional},
			failing:      []string{"additional"},
			wantExitCode: errcode.AdditionalImgErr,
		},
		{
			name:         "archive failure without batch error is returned as is",
			collector:    allTypes,
			archiveErr:   archiveErr,
			wantArchived: []string{testDest("release"), testDest("catalog"), testDest("operand"), testDest("additional"), testDest("helm"), rebuiltCatalog},
			wantExitCode: errcode.GenericErr,
			wantErr:      []error{archiveErr},
			wantHistory:  true,
		},
		{
			name:         "archive failure keeps the operator batch error",
			collector:    allTypes,
			failing:      []string{"operand"},
			archiveErr:   archiveErr,
			wantArchived: []string{testDest("release"), testDest("catalog"), testDest("additional"), testDest("helm"), rebuiltCatalog},
			wantExitCode: errcode.GenericErr | errcode.OperatorErr,
			wantErr:      []error{archiveErr},
		},
		{
			name:         "metadata failure keeps the operator batch error",
			collector:    allTypes,
			failing:      []string{"operand"},
			blockMetaDir: true,
			wantExitCode: errcode.GenericErr | errcode.OperatorErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			logsDir := t.TempDir()
			if tc.blockMetaDir {
				// a file where the metadata directory should be makes recording the operand platforms fail
				require.NoError(t, os.WriteFile(filepath.Join(workDir, config.InternalDir), nil, 0o600))
			}

			var worker batch.BatchInterface = &batch.ChannelConcurrentBatch{
				Log:              clog.New("error"),
				LogsDir:          logsDir,
				Mirror:           failingMirror(tc.failing),
				MaxGoroutines:    1,
				SynchedTimeStamp: "20261130_000000",
			}
			if tc.unexpected {
				worker = Batch{Fail: true}
			}
			archiver := &recordingArchiver{err: tc.archiveErr}
			log := &recordingLogger{PluggableLoggerInterface: clog.New("error")}
			ex := &ExecutorSchema{
				Log: log,
				Opts: &mirror.CopyOptions{
					Global:           &mirror.GlobalOptions{WorkingDir: workDir},
					Mode:             mirror.MirrorToDisk,
					RemoveSignatures: true,
					LocalStorageFQDN: "localhost:55000",
				},
				Operator:            tc.collector,
				Release:             tc.collector,
				AdditionalImages:    tc.collector,
				HelmCollector:       tc.collector,
				Batch:               worker,
				CatalogBuilder:      &imagebuilder.GCRCatalogBuilder{},
				MirrorArchiver:      archiver,
				LocalStorageService: *reg,
				LogsDir:             logsDir,
			}
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())

			err := ex.RunMirrorToDisk(cmd, nil)

			assertExitCode(t, err, tc.wantExitCode)
			for _, want := range tc.wantErr {
				assert.ErrorIs(t, err, want)
			}
			if tc.wantExitCode&^errcode.GenericErr != 0 {
				// the original batch error and its mirroring errors file are kept
				var batchErr *batch.BatchError
				assert.ErrorAs(t, err, &batchErr)
				assertFileCount(t, filepath.Join(logsDir, "mirroring_errors_*.txt"), 1)
			}
			assertArchive(t, archiver, log, tc.wantArchived)
			// only the archive of a fully successful mirroring updates the history
			assert.Equal(t, tc.wantHistory, archiver.updateHistory, "history updated")
			if !tc.blockMetaDir {
				// the pinned configs and the metadata are written only for an archive
				assertPostBatchFiles(t, workDir, tc.wantArchived != nil)
			}
		})
	}
}

// assertExitCode checks the code cmd/oc-mirror derives from err: it uses a direct type
// assertion, so the returned error itself must implement CodeExiter.
func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()
	switch want {
	case 0:
		assert.NoError(t, err)
	case errcode.GenericErr:
		require.Error(t, err)
		assert.NotImplements(t, (*CodeExiter)(nil), err)
	default:
		require.Implements(t, (*CodeExiter)(nil), err)
		var exiter CodeExiter
		require.ErrorAs(t, err, &exiter)
		assert.Equal(t, want, exiter.ExitCode())
	}
}

// assertArchive checks that the archive is built, with the copied images only, when expected.
func assertArchive(t *testing.T, archiver *recordingArchiver, log *recordingLogger, wantArchived []string) {
	t.Helper()
	assert.Equal(t, wantArchived != nil, archiver.called, "BuildArchive called")
	assert.Equal(t, wantArchived != nil, log.contains("Preparing the tarball archive"), "archive preparation logged")
	archived := make([]string, 0, len(archiver.schema.AllImages))
	for _, img := range archiver.schema.AllImages {
		archived = append(archived, img.Destination)
	}
	assert.ElementsMatch(t, wantArchived, archived)
}

func assertPostBatchFiles(t *testing.T, workDir string, written bool) {
	t.Helper()
	want := 0
	if written {
		want = 1
	}
	for _, pattern := range []string{"isc_pinned_*.yaml", "disc_pinned_*.yaml", config.VersionMetadataPath, config.SkippedImagesPath} {
		assertFileCount(t, filepath.Join(workDir, pattern), want)
	}
}

func assertFileCount(t *testing.T, pattern string, want int) {
	t.Helper()
	matches, err := filepath.Glob(pattern)
	require.NoError(t, err)
	assert.Len(t, matches, want, pattern)
}

func testOrigin(name string) string {
	return "docker://registry.example.com/test/" + name + ":v1"
}

func testDest(name string) string {
	return "docker://localhost:55000/test/" + name + ":v1"
}

func testImage(name string, imgType v2alpha1.ImageType) v2alpha1.CopyImageSchema {
	return v2alpha1.CopyImageSchema{Origin: testOrigin(name), Source: testOrigin(name), Destination: testDest(name), Type: imgType}
}

func testCatalog() v2alpha1.CopyImageSchema {
	catalog := testImage("catalog", v2alpha1.TypeOperatorCatalog)
	catalog.RebuiltTag = "rebuilt"
	return catalog
}

// typedCollector returns typed images from the collector of their type, so that the
// totals computed by CollectAll match the images copied by the batch worker.
type typedCollector struct {
	release, operator, additional, helm []v2alpha1.CopyImageSchema
}

func (c typedCollector) ReleaseImageCollector(context.Context) (v2alpha1.CollectorSchema, error) {
	return v2alpha1.CollectorSchema{AllImages: c.release}, nil
}

func (c typedCollector) GraphImage() (string, error) { return "", nil }

func (c typedCollector) ReleaseImage(context.Context) (string, error) { return "", nil }

func (c typedCollector) OperatorImageCollector(context.Context) (v2alpha1.CollectorSchema, error) {
	return v2alpha1.CollectorSchema{AllImages: c.operator}, nil
}

func (c typedCollector) AdditionalImagesCollector(context.Context) (v2alpha1.CollectorSchema, error) {
	return v2alpha1.CollectorSchema{AllImages: c.additional}, nil
}

func (c typedCollector) HelmImageCollector(context.Context) (v2alpha1.CollectorSchema, error) {
	return v2alpha1.CollectorSchema{AllImages: c.helm}, nil
}

// failingMirror fails to copy the test images with the given names.
type failingMirror []string

func (m failingMirror) Run(_ context.Context, src, _ string, _ mirror.Mode, _ *mirror.CopyOptions) error {
	if slices.ContainsFunc(m, func(name string) bool { return src == testOrigin(name) }) {
		return errors.New("manifest unknown")
	}
	return nil
}

func (m failingMirror) Check(context.Context, string, *mirror.CopyOptions, bool) (bool, error) {
	return true, nil
}

type recordingArchiver struct {
	err           error
	called        bool
	schema        v2alpha1.CollectorSchema
	updateHistory bool
}

func (a *recordingArchiver) BuildArchive(_ context.Context, schema v2alpha1.CollectorSchema, onBlobsGathered func(), updateHistory bool) error {
	a.called = true
	a.schema = schema
	a.updateHistory = updateHistory
	if onBlobsGathered != nil {
		onBlobsGathered()
	}
	return a.err
}

type recordingLogger struct {
	clog.PluggableLoggerInterface
	mu    sync.Mutex
	infos []string
}

func (l *recordingLogger) Info(msg string, val ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.infos = append(l.infos, fmt.Sprintf(msg, val...))
}

func (l *recordingLogger) contains(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.ContainsFunc(l.infos, func(info string) bool { return strings.Contains(info, substr) })
}
