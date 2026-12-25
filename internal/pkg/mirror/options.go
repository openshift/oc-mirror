package mirror

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	imgspecv1 "github.com/opencontainers/image-spec/specs-go/v1"
	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	commonFlag "go.podman.io/common/pkg/flag"
	"go.podman.io/common/pkg/retry"
	"go.podman.io/image/v5/manifest"
	"go.podman.io/image/v5/signature"
	"go.podman.io/image/v5/types"
)

const defaultUserAgent string = "oc-mirror"

// errorShouldDisplayUsage is a subtype of error used by command handlers to indicate that cli.ShowSubcommandHelp should be called.
type ErrorShouldDisplayUsage struct {
	Error error
}

type GlobalOptions struct {
	LogLevel               string        // one of info, debug, trace
	PolicyPath             string        // Path to a signature verification policy file
	SecurePolicy           bool          // Use an "allow everything" signature verification policy
	RegistriesDirPath      string        // Path to a "registries.d" registry configuration directory
	OverrideArch           string        // Architecture to use for choosing images, instead of the runtime one
	OverrideOS             string        // OS to use for choosing images, instead of the runtime one
	OverrideVariant        string        // Architecture variant to use for choosing images, instead of the runtime one
	CommandTimeout         time.Duration // Timeout for the command execution
	RegistriesConfPath     string        // Path to the "registries.conf" file
	TmpDir                 string        // Path to use for big temporary files
	WorkingDir             string        // working directory
	From                   string        // local storage for diskToMirror workflow
	Port                   uint16        // HTTP port used by oc-mirror's local storage instance
	ConfigPath             string        // Path to use for imagesetconfig
	Quiet                  bool          // Suppress output information when copying images
	Force                  bool          // Force the copy/mirror even if there is nothing to update
	V2                     bool          // Redirect the flow to oc-mirror v2 - PLEASE DO NOT USE that. V2 is still under development and it is not ready to be used.
	CpuProf                bool          // Enable CPU profiling
	MemProf                bool          // Enable Memory profiling
	MaxNestedPaths         int           // Sets the maximum allowed path-components on the destination registry
	StrictArchiving        bool          // If set, generates archives that are strictly less than `archiveSize`, failing for files that exceed that limit.
	SinceString            string        // Sets the date since which all content mirrored after is included in the archive
	Since                  time.Time     // Sets the date since which all content mirrored after is included in the archive
	DeleteGenerate         bool          // Used to generate the delete-images.yaml file , mandatory fist step in the delete workflow
	DeleteSignatures       bool          // Used to delete the container image signatures, for multi arch images, it deletes only the manifest list signature
	DeleteDestination      string        // Used primarily for delete - denotes the remote registry to delete from
	ForceCacheDelete       bool          // Used to force delete the local cache
	DeleteID               string        // This flag is used to append to the artifacts created by the delete functionality
	DeleteYaml             string        // This flag will use the contents of the indicated yaml as basis to delete the local cache and remote registry
	CacheDir               string        // Path to the cache directory
	IsTerminal             bool          // Whether we're running in a terminal console or not
	IgnoreReleaseSignature bool          // Ignore release signatures, used primarily for qe testing unpublished signatures
}

type CopyOptions struct {
	Global              *GlobalOptions
	DeprecatedTLSVerify *DeprecatedTLSVerifyOption
	SrcImage            *imageOptions
	DestImage           *imageDestOptions
	RetryOpts           *retry.Options
	// RetryTimesExplicit is set when --retry-times was given on the command
	// line. An explicit budget also retries failed signature-tag repairs
	// (see retryOptionsFrom).
	RetryTimesExplicit bool
	// Log records signature-tag repair. Nil stays quiet.
	Log                      clog.PluggableLoggerInterface
	AdditionalTags           []string  // For docker-archive: destinations, in addition to the name:tag specified as destination, also add these
	RemoveSignatures         bool      // Do not copy signatures from the source image
	RemoveOciArtifacts       string    // Empty disables removal; "all" excludes supported artifact children before copying
	SignByFingerprint        string    // Sign the image using a GPG key with the specified fingerprint
	SignBySigstorePrivateKey string    // Sign the image using a sigstore private key
	SignPassphraseFile       string    // Path pointing to a passphrase file when signing (for either signature format, but only one of them)
	SignIdentity             string    // Identity of the signed image, must be a fully specified docker reference
	DigestFile               string    // Write digest to this file
	Format                   string    // Force conversion of the image to a specified format
	All                      bool      // Copy all of the images if the source is a list
	MultiArch                string    // How to handle multi architecture images
	InstancePlatforms        []string  // Platform specifications (e.g., "linux/amd64", "linux/arm64") for multi-arch images
	PreserveDigests          bool      // Preserve digests during copy
	EncryptLayer             []int     // The list of layers to encrypt
	EncryptionKeys           []string  // Keys needed to encrypt the image
	DecryptionKeys           []string  // Keys needed to decrypt the image
	Mode                     string    // possible values: mirrorToDisk, disktoMirror or mirrorToMirror
	IsDryRun                 bool      // generates a mappings.txt without performing the mirroring
	IsDryRunManifestLists    bool      // dry run that also inspects manifest lists and includes sub-digests
	Dev                      bool      // developer mode - will be removed when completed
	Destination              string    // what to target to
	UUID                     uuid.UUID // set uuid
	ImageType                string    // release, catalog-operator, additionalImage
	Stdout                   io.Writer
	ParallelLayerImages      uint   // number of image layers to copy/delete concurrently
	ParallelImages           uint   // number of images to copy/delete concurrently
	Function                 string // copy or delete (default is copy)
	LocalStorageFQDN         string
	RootlessStoragePath      string // used to override the container rootlesss storage path (usually set in /etc/containers/storage.conf)
}

// deprecatedTLSVerifyOption represents a deprecated --tls-verify option,
// which was accepted for all subcommands, for a time.
// Every user should call deprecatedTLSVerifyOption.warnIfUsed() as part of handling the CLI,
// whether or not the value actually ends up being used.
// DO NOT ADD ANY NEW USES OF THIS; just call dockerImageFlags with an appropriate, possibly empty, flagPrefix.
type DeprecatedTLSVerifyOption struct {
	tlsVerify commonFlag.OptionalBool // Warn if this is used, or even if it is ignored.
}

// sharedImageOptions collects CLI flags which are image-related, but do not change across images.
// This really should be a part of globalOptions, but that would break existing users of (skopeo copy --authfile=).
type SharedImageOptions struct {
	authFilePath string // Path to a */containers/auth.json
}

// dockerImageOptions collects CLI flags specific to the "docker" transport, which are
// the same across subcommands, but may be different for each image
// (e.g. may differ between the source and destination of a copy)
type dockerImageOptions struct {
	global              *GlobalOptions             // May be shared across several imageOptions instances.
	shared              *SharedImageOptions        // May be shared across several imageOptions instances.
	deprecatedTLSVerify *DeprecatedTLSVerifyOption // May be shared across several imageOptions instances, or nil.
	authFilePath        commonFlag.OptionalString  // Path to a */containers/auth.json (prefixed version to override shared image option).
	credsOption         commonFlag.OptionalString  // username[:password] for accessing a registry
	userName            commonFlag.OptionalString  // username for accessing a registry
	password            commonFlag.OptionalString  // password for accessing a registry
	registryToken       commonFlag.OptionalString  // token to be used directly as a Bearer token when accessing the registry
	dockerCertPath      string                     // A directory using Docker-like *.{crt,cert,key} files for connecting to a registry or a daemon
	TlsVerify           bool                       // Require HTTPS and verify certificates (for docker: and docker-daemon:)
	noCreds             bool                       // Access the registry anonymously
}

// imageOptions collects CLI flags which are the same across subcommands, but may be different for each image
// (e.g. may differ between the source and destination of a copy)
type imageOptions struct {
	*dockerImageOptions
	sharedBlobDir    string // A directory to use for OCI blobs, shared across repositories
	dockerDaemonHost string // docker-daemon: host to connect to
}

// imageDestOptions is a superset of imageOptions specialized for image destinations.
type imageDestOptions struct {
	*imageOptions
	dirForceCompression         bool                   // Compress layers when saving to the dir: transport
	dirForceDecompression       bool                   // Decompress layers when saving to the dir: transport
	ociAcceptUncompressedLayers bool                   // Whether to accept uncompressed layers in the oci: transport
	compressionFormat           string                 // Format to use for the compression
	compressionLevel            commonFlag.OptionalInt // Level to use for the compression
	precomputeDigests           bool                   // Precompute digests to dedup layers when saving to the docker: transport
}

func (cp CopyOptions) IsMirrorToDisk() bool {
	return cp.Mode == MirrorToDisk
}

func (cp CopyOptions) IsMirrorToMirror() bool {
	return cp.Mode == MirrorToMirror
}

func (cp CopyOptions) IsDiskToMirror() bool {
	return cp.Mode == DiskToMirror
}
func (cp CopyOptions) IsDeleteMode() bool {
	return cp.Function == string(DeleteMode)
}

// noteCloseFailure returns (possibly-nil) err modified to account for (non-nil) closeErr.
// The error for closeErr is annotated with description (which is not a format string)
// Typical usage:
//
//	defer func() {
//		if err := something.Close(); err != nil {
//			returnedErr = noteCloseFailure(returnedErr, "closing something", err)
//		}
//	}
func NoteCloseFailure(err error, description string, closeErr error) error {
	// We don’t accept a Closer() and close it ourselves because signature.PolicyContext has .Destroy(), not .Close().
	// This also makes it harder for a caller to do
	//     defer noteCloseFailure(returnedErr, …)
	// which doesn’t use the right value of returnedErr, and doesn’t update it.
	if err == nil {
		return fmt.Errorf("%s: %w", description, closeErr)
	}
	// In this case we prioritize the primary error for use with %w; closeErr is usually less relevant, or might be a consequence of the primary erorr.
	return fmt.Errorf("%w (%s: %v)", err, description, closeErr)
}

// commandAction intermediates between the RunE interface and the real handler,
// primarily to ensure that cobra.Command is not available to the handler, which in turn
// makes sure that the cmd.Flags() etc. flag access functions are not used,
// and everything is done using the *Options structures and the *Var() methods of cmd.Flag().
// handler may return errorShouldDisplayUsage to cause c.Help to be called.
func CommandAction(handler func(args []string, stdout io.Writer) error) func(cmd *cobra.Command, args []string) error {
	return func(c *cobra.Command, args []string) error {
		err := handler(args, c.OutOrStdout())
		return err
	}
}

// warnIfUsed warns if tlsVerify was set by the user, and suggests alternatives (which should
// start with "--").
// Every user should call this as part of handling the CLI, whether or not the value actually
// ends up being used.
func (opts *DeprecatedTLSVerifyOption) WarnIfUsed(alternatives []string) {
	if opts.tlsVerify.Present() {
		logrus.Warnf("'--tls-verify' is deprecated, instead use: %s", strings.Join(alternatives, ", "))
	}
}

// deprecatedTLSVerifyFlags prepares the CLI flag writing into deprecatedTLSVerifyOption, and the managed deprecatedTLSVerifyOption structure.
// DO NOT ADD ANY NEW USES OF THIS; just call dockerImageFlags with an appropriate, possibly empty, flagPrefix.
func DeprecatedTLSVerifyFlags() (pflag.FlagSet, *DeprecatedTLSVerifyOption) {
	opts := DeprecatedTLSVerifyOption{}
	fs := pflag.FlagSet{}
	flag := commonFlag.OptionalBoolFlag(&fs, &opts.tlsVerify, "tls-verify", "require HTTPS and verify certificates when accessing the container registry")
	flag.Hidden = true
	return fs, &opts
}

// sharedImageFlags prepares a collection of CLI flags writing into sharedImageOptions, and the managed sharedImageOptions structure.
func SharedImageFlags() (pflag.FlagSet, *SharedImageOptions) {
	opts := SharedImageOptions{}
	fs := pflag.FlagSet{}
	fs.StringVar(&opts.authFilePath, "authfile", os.Getenv("REGISTRY_AUTH_FILE"), "path of the authentication file. Default is ${XDG_RUNTIME_DIR}/containers/auth.json")
	return fs, &opts
}

// dockerImageFlags prepares a collection of docker-transport specific CLI flags
// writing into imageOptions, and the managed imageOptions structure.
func dockerImageFlags(global *GlobalOptions, shared *SharedImageOptions, deprecatedTLSVerify *DeprecatedTLSVerifyOption, flagPrefix, credsOptionAlias string) (pflag.FlagSet, *imageOptions) {
	flags := imageOptions{
		dockerImageOptions: &dockerImageOptions{
			global:              global,
			shared:              shared,
			deprecatedTLSVerify: deprecatedTLSVerify,
		},
	}

	fs := pflag.FlagSet{}
	if flagPrefix != "" {
		// the non-prefixed flag is handled by a shared flag.
		fs.Var(commonFlag.NewOptionalStringValue(&flags.authFilePath), flagPrefix+"authfile", "path of the authentication file. Default is ${XDG_RUNTIME_DIR}/containers/auth.json")
	}
	fs.Var(commonFlag.NewOptionalStringValue(&flags.credsOption), flagPrefix+"creds", "Use `USERNAME[:PASSWORD]` for accessing the registry")
	fs.Var(commonFlag.NewOptionalStringValue(&flags.userName), flagPrefix+"username", "Username for accessing the registry")
	fs.Var(commonFlag.NewOptionalStringValue(&flags.password), flagPrefix+"password", "Password for accessing the registry")
	if credsOptionAlias != "" {
		// This is horribly ugly, but we need to support the old option forms of (skopeo copy) for compatibility.
		// Don't add any more cases like this.
		f := fs.VarPF(commonFlag.NewOptionalStringValue(&flags.credsOption), credsOptionAlias, "", "Use `USERNAME[:PASSWORD]` for accessing the registry")
		f.Hidden = true
	}
	fs.Var(commonFlag.NewOptionalStringValue(&flags.registryToken), flagPrefix+"registry-token", "Provide a Bearer token for accessing the registry")
	fs.StringVar(&flags.dockerCertPath, flagPrefix+"cert-dir", "", "use certificates at `PATH` (*.crt, *.cert, *.key) to connect to the registry or daemon")

	fs.BoolVar(&flags.TlsVerify, flagPrefix+"tls-verify", true, "require HTTPS and verify certificates when talking to the container registry or daemon")
	fs.BoolVar(&flags.noCreds, flagPrefix+"no-creds", false, "Access the registry anonymously")
	return fs, &flags
}

// imageFlags prepares a collection of CLI flags writing into imageOptions, and the managed imageOptions structure.
func ImageSrcFlags(global *GlobalOptions, shared *SharedImageOptions, deprecatedTLSVerify *DeprecatedTLSVerifyOption, flagPrefix, credsOptionAlias string) (pflag.FlagSet, *imageOptions) {
	fs := pflag.FlagSet{}

	dockerFlags, opts := dockerImageFlags(global, shared, deprecatedTLSVerify, flagPrefix, credsOptionAlias)

	fs.StringVar(&opts.sharedBlobDir, flagPrefix+"shared-blob-dir", "", "`DIRECTORY` to use to share blobs across OCI repositories")
	fs.StringVar(&opts.dockerDaemonHost, flagPrefix+"daemon-host", "", "use docker daemon host at `HOST` (docker-daemon: only)")
	fs.AddFlagSet(&dockerFlags)
	return fs, opts
}

func RetryFlags() (pflag.FlagSet, *retry.Options) {
	opts := retry.Options{}
	fs := pflag.FlagSet{}
	fs.IntVar(&opts.MaxRetry, "retry-times", 5, "the number of times to possibly retry (all errors are retried except permanent ones: interrupted runs, invalid credentials, unknown images, and other definitive client errors)")
	fs.DurationVar(&opts.Delay, "retry-delay", 0, "delay between 2 retries (default 0 uses exponential backoff, set value uses constant delay)")
	return fs, &opts
}

// getPolicyContext returns a *signature.PolicyContext based on opts.
func (opts *GlobalOptions) GetPolicyContext(mode Mode) (*signature.PolicyContext, error) {
	var policy *signature.Policy // This could be cached across calls in opts.
	var err error
	// OCPSTRAT-1869: CLID-289:
	// Signature mirroring: when mode is disk to mirror, the source image is in the oc-mirror cache.
	// We don't need to verify signatures coming from the cache for 2 reasons:
	// * hard to generate a policy and guess all policyRequirements for all images in the cache
	// * the images in the cache have already been verified during mirror to disk workflow

	switch {
	case !opts.SecurePolicy || mode == DiskToMirror:
		policy = &signature.Policy{Default: []signature.PolicyRequirement{signature.NewPRInsecureAcceptAnything()}}
	case opts.PolicyPath == "":
		policy, err = signature.DefaultPolicy(nil)
	default:
		policy, err = signature.NewPolicyFromFile(opts.PolicyPath)
	}

	if err != nil {
		return nil, fmt.Errorf("error getting policy context %w", err)
	}

	var policyCtx *signature.PolicyContext
	if policyCtx, err = signature.NewPolicyContext(policy); err != nil {
		return nil, fmt.Errorf("error creating new policy context %w", err)
	}

	return policyCtx, nil
}

// commandTimeoutContext returns a context.Context and a cancellation callback based on opts.
// The caller should usually "defer cancel()" immediately after calling this.
func (opts *GlobalOptions) CommandTimeoutContext() (context.Context, context.CancelFunc) {
	ctx := context.Background()
	var cancel context.CancelFunc = func() {
		// empty function - its ok for now
	}
	if opts.CommandTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, opts.CommandTimeout)
	}
	return ctx, cancel
}

// newSystemContext returns a *types.SystemContext corresponding to opts.
// It is guaranteed to return a fresh instance, so it is safe to make additional updates to it.
func (opts *GlobalOptions) NewSystemContext() *types.SystemContext {
	ctx := &types.SystemContext{
		RegistriesDirPath:        opts.RegistriesDirPath,
		ArchitectureChoice:       opts.OverrideArch,
		OSChoice:                 opts.OverrideOS,
		VariantChoice:            opts.OverrideVariant,
		SystemRegistriesConfPath: opts.RegistriesConfPath,
		BigFilesTemporaryDir:     opts.TmpDir,
		DockerRegistryUserAgent:  defaultUserAgent,
	}
	return ctx
}

// newSystemContext returns a *types.SystemContext corresponding to opts.
// It is guaranteed to return a fresh instance, so it is safe to make additional updates to it.
func (opts *imageOptions) NewSystemContext() (*types.SystemContext, error) {
	// *types.SystemContext instance from globalOptions
	//  imageOptions option overrides the instance if both are present.
	ctx := opts.global.NewSystemContext()
	ctx.DockerCertPath = opts.dockerCertPath
	ctx.OCISharedBlobDirPath = opts.sharedBlobDir
	ctx.AuthFilePath = opts.shared.authFilePath
	ctx.DockerDaemonHost = opts.dockerDaemonHost
	ctx.DockerDaemonCertPath = opts.dockerCertPath

	if opts.dockerImageOptions.authFilePath.Present() {
		ctx.AuthFilePath = opts.dockerImageOptions.authFilePath.Value()
	}
	if opts.deprecatedTLSVerify != nil && opts.deprecatedTLSVerify.tlsVerify.Present() {
		// If both this deprecated option and a non-deprecated option is present, we use the latter value.
		ctx.DockerInsecureSkipTLSVerify = types.NewOptionalBool(!opts.deprecatedTLSVerify.tlsVerify.Value())
	}

	ctx.DockerDaemonInsecureSkipTLSVerify = !opts.TlsVerify
	ctx.DockerInsecureSkipTLSVerify = types.NewOptionalBool(!opts.TlsVerify)

	if err := opts.validateCredentials(); err != nil {
		return nil, err
	}

	if err := opts.setAuthConfig(ctx); err != nil {
		return nil, err
	}

	if opts.registryToken.Present() {
		ctx.DockerBearerRegistryToken = opts.registryToken.Value()
	}
	if opts.noCreds {
		ctx.DockerAuthConfig = &types.DockerAuthConfig{}
	}

	return ctx, nil
}

func (opts *imageOptions) validateCredentials() error {
	if opts.credsOption.Present() && opts.noCreds {
		return errors.New("creds and no-creds cannot be specified at the same time")
	}
	if opts.userName.Present() && opts.noCreds {
		return errors.New("username and no-creds cannot be specified at the same time")
	}
	if opts.credsOption.Present() && opts.userName.Present() {
		return errors.New("creds and username cannot be specified at the same time")
	}

	// if any of username or password is present, then both are expected to be present
	if opts.userName.Present() != opts.password.Present() {
		if opts.userName.Present() {
			return errors.New("password must be specified when username is specified")
		}
		return errors.New("username must be specified when password is specified")
	}

	return nil
}

func (opts *imageOptions) setAuthConfig(ctx *types.SystemContext) error {
	if opts.credsOption.Present() {
		var err error
		ctx.DockerAuthConfig, err = getDockerAuth(opts.credsOption.Value())
		if err != nil {
			return err
		}
	} else if opts.userName.Present() {
		ctx.DockerAuthConfig = &types.DockerAuthConfig{
			Username: opts.userName.Value(),
			Password: opts.password.Value(),
		}
	}
	return nil
}

func parseCreds(creds string) (string, string, error) {
	if creds == "" {
		return "", "", errors.New("credentials can't be empty")
	}
	up := strings.SplitN(creds, ":", 2)
	if len(up) == 1 {
		return up[0], "", nil
	}
	if up[0] == "" {
		return "", "", errors.New("username can't be empty")
	}
	return up[0], up[1], nil
}

func getDockerAuth(creds string) (*types.DockerAuthConfig, error) {
	username, password, err := parseCreds(creds)
	if err != nil {
		return nil, err
	}
	return &types.DockerAuthConfig{
		Username: username,
		Password: password,
	}, nil
}

// imageDestFlags prepares a collection of CLI flags writing into imageDestOptions, and the managed imageDestOptions structure.
func ImageDestFlags(global *GlobalOptions, shared *SharedImageOptions, deprecatedTLSVerify *DeprecatedTLSVerifyOption, flagPrefix, credsOptionAlias string) (pflag.FlagSet, *imageDestOptions) {
	fs := pflag.FlagSet{}
	genericFlags, genericOptions := dockerImageFlags(global, shared, deprecatedTLSVerify, flagPrefix, credsOptionAlias)
	opts := imageDestOptions{imageOptions: genericOptions}
	fs.AddFlagSet(&genericFlags)
	fs.BoolVar(&opts.dirForceCompression, flagPrefix+"compress", false, "Compress tarball image layers when saving to directory using the 'dir' transport. (default is same compression type as source)")
	fs.BoolVar(&opts.dirForceDecompression, flagPrefix+"decompress", false, "Decompress tarball image layers when saving to directory using the 'dir' transport. (default is same compression type as source)")
	fs.BoolVar(&opts.ociAcceptUncompressedLayers, flagPrefix+"oci-accept-uncompressed-layers", false, "Allow uncompressed image layers when saving to an OCI image using the 'oci' transport. (default is to compress things that aren't compressed)")
	fs.StringVar(&opts.compressionFormat, flagPrefix+"compress-format", "", "`FORMAT` to use for the compression")
	fs.Var(commonFlag.NewOptionalIntValue(&opts.compressionLevel), flagPrefix+"compress-level", "`LEVEL` to use for the compression")
	fs.BoolVar(&opts.precomputeDigests, flagPrefix+"precompute-digests", false, "Precompute digests to prevent uploading layers already on the registry using the 'docker' transport.")
	fs.StringVar(&opts.sharedBlobDir, flagPrefix+"shared-blob-dir", "", "`DIRECTORY` to use to share blobs across OCI repositories")
	fs.StringVar(&opts.dockerDaemonHost, flagPrefix+"daemon-host", "", "use docker daemon host at `HOST` (docker-daemon: only)")
	return fs, &opts
}

// parseManifestFormat parses format parameter for copy and sync command.
// It returns string value to use as manifest MIME type
func ParseManifestFormat(manifestFormat string) (string, error) {
	switch manifestFormat {
	case "oci":
		return imgspecv1.MediaTypeImageManifest, nil
	case "v2s1":
		return manifest.DockerV2Schema1SignedMediaType, nil
	case "v2s2":
		return manifest.DockerV2Schema2MediaType, nil
	default:
		return "", fmt.Errorf("unknown format %q. Choose one of the supported formats: 'oci', 'v2s1', or 'v2s2'", manifestFormat)
	}
}

func (c CopyOptions) IsCopy() bool {
	return c.Function == "copy"
}

func (c CopyOptions) IsDelete() bool {
	return c.Function == "delete"
}
