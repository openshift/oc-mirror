package v2alpha1

import (
	"fmt"
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
	"github.com/openshift/oc-mirror/v2/internal/pkg/image"
)

// ImageSetConfiguration object kind.
const ImageSetConfigurationKind = "ImageSetConfiguration"

// ImageSetConfiguration configures image set creation.
type ImageSetConfiguration struct {
	metav1.TypeMeta `json:",inline"`
	// ImageSetConfigurationSpec defines the global configuration for an imageset.
	ImageSetConfigurationSpec `json:",inline"`
}

// ImageSetConfigurationSpec defines the global configuration for an imageset.
type ImageSetConfigurationSpec struct {
	// Mirror defines the configuration for content types within the imageset.
	Mirror Mirror `json:"mirror"`
	// ArchiveSize is the size of the segmented archive in GB
	ArchiveSize int64 `json:"archiveSize,omitempty"`
}

// DeleteImageSetConfiguration object kind.
const DeleteImageSetConfigurationKind = "DeleteImageSetConfiguration"

// DeleteImageSetConfiguration configures image set creation.
type DeleteImageSetConfiguration struct {
	metav1.TypeMeta `json:",inline"`
	// DeleteImageSetConfigurationSpec defines the global configuration for an imageset.
	DeleteImageSetConfigurationSpec `json:",inline"`
}

// DeleteImageSetConfigurationSpec defines the global configuration for a delete imageset.
// This is to ensure a clean differentiation between delete and mirror
// and is designed to avoid accidental deletion of images (when using imagesetconfig)
type DeleteImageSetConfigurationSpec struct {
	// Delete defines the configuration for content types within the imageset.
	Delete Delete `json:"delete"`
}

// Mirror defines the configuration for content types within the imageset.
type Mirror struct {
	// Platform defines the configuration for OpenShift and OKD platform types.
	Platform Platform `json:"platform,omitempty,omitzero"`
	// Operators defines the configuration for Operator content types.
	Operators []Operator `json:"operators,omitempty"`
	// AdditionalImages defines the configuration for a list
	// of individual image content types.
	AdditionalImages []AdditionalImage `json:"additionalImages,omitempty"`
	// Helm define the configuration for Helm content types.
	Helm Helm `json:"helm,omitempty,omitzero"`
	// BlockedImages define a list of images that will be blocked
	// from the mirroring process if they exist in other content
	// types in the configuration.
	BlockedImages []BlockedImage `json:"blockedImages,omitempty"`
	// Samples defines the configuration for Sample content types.
	// This is currently not implemented.
	Samples []SampleImage `json:"samples,omitempty"`
}

// Delete defines the configuration for content types within the imageset.
type Delete struct {
	// Platform defines the configuration for OpenShift and OKD platform types.
	Platform Platform `json:"platform,omitempty,omitzero"`
	// Operators defines the configuration for Operator content types.
	Operators []Operator `json:"operators,omitempty"`
	// AdditionalImages defines the configuration for a list
	// of individual image content types.
	AdditionalImages []AdditionalImage `json:"additionalImages,omitempty"`
	// Helm define the configuration for Helm content types.
	Helm Helm `json:"helm,omitempty,omitzero"`
	// Samples defines the configuration for Sample content types.
	// This is currently not implemented.
	Samples []SampleImage `json:"samples,omitempty"`
}

// Platform defines the configuration for OpenShift and OKD platform types.
type Platform struct {
	// TargetImageRepo sets the payload repository relative to the destination
	// registry (default: openshift/release-images). It applies to mirror-to-mirror,
	// disk-to-mirror, and deletion; mirror-to-disk always uses the default repository.
	TargetImageRepo string `json:"targetImageRepo,omitempty"`
	// TargetComponentRepo sets the component repository, including kubevirt images
	// (default: openshift/release), with the same rules as TargetImageRepo.
	// Neither field changes tags or the graph repository.
	TargetComponentRepo string `json:"targetComponentRepo,omitempty"`
	// Graph defines whether Cincinnati graph data will
	// downloaded and publish
	Graph bool `json:"graph,omitempty"`
	// Channels defines the configuration for individual
	// OCP and OKD channels
	Channels []ReleaseChannel `json:"channels,omitempty"`
	// Architectures defines one or more architectures
	// to mirror for the release image. This is defined at the
	// platform level to enable cross-channel upgrades.
	//
	// Deprecated: Use Platforms instead for fine-grained OS/Architecture control.
	//
	// For backward compatibility, if Platforms is empty and Architectures is set,
	// it will be interpreted as linux/<arch> for each architecture.
	Architectures []string `json:"architectures,omitempty"`
	// Platforms defines one or more OS/Architecture pairs to mirror
	// for multi-architecture release images. If empty and Architectures is empty,
	// defaults to linux/amd64. This is defined at the platform level to enable
	// cross-channel upgrades.
	// Example: [{OS: "linux", Architecture: "amd64"}, {OS: "linux", Architecture: "arm64"}]
	Platforms []InstancePlatformFilter `json:"platforms,omitempty"`
	// This new field will allow the diskToMirror functionality
	// to copy from a release location on disk
	Release string `json:"release,omitempty"`
	// The kubeVirtContainer flag when set to true (default false)
	// will be used to extract the kubeVirtContainer image
	// from the release payload file 0000_50_installer_coreos-bootimages
	KubeVirtContainer bool `json:"kubeVirtContainer,omitempty"`
}

func (p Platform) DeepCopy() Platform {
	platformCopy := p

	platformCopy.Channels = make([]ReleaseChannel, len(p.Channels))
	copy(platformCopy.Channels, p.Channels)

	platformCopy.Architectures = make([]string, len(p.Architectures))
	copy(platformCopy.Architectures, p.Architectures)

	platformCopy.Platforms = make([]InstancePlatformFilter, len(p.Platforms))
	copy(platformCopy.Platforms, p.Platforms)

	return platformCopy
}

// ReleaseChannel defines the configuration for individual
// OCP and OKD channels
type ReleaseChannel struct {
	Name string `json:"name"`
	// Type of the platform in the context of this tool.
	// See the PlatformType enum for options. OCP is the default.
	Type PlatformType `json:"type"`
	// MinVersion is minimum version in the
	// release channel to mirror
	MinVersion string `json:"minVersion,omitempty"`
	// MaxVersion is maximum version in the
	// release channel to mirror
	MaxVersion string `json:"maxVersion,omitempty"`
	// ShortestPath mode calculates the shortest path
	// between the min and mav version
	ShortestPath bool `json:"shortestPath,omitempty"`
	// Full mode set the MinVersion to the
	// first release in the channel and the MaxVersion
	// to the last release in the channel.
	Full bool `json:"full,omitempty"`
}

// IsHeadsOnly determine if the mode set mirrors only channel head.
// Setting MaxVersion will override this setting.
func (r ReleaseChannel) IsHeadsOnly() bool {
	return !r.Full
}

// Operator defines the configuration for operator catalog mirroring.
type Operator struct {
	// Mirror specific operator packages, channels, and versions, and their dependencies.
	// If HeadsOnly is true, these objects are mirrored on top of heads of all channels.
	// Otherwise, only these specific objects are mirrored.
	IncludeConfig `json:",inline"`
	// Catalog image to mirror. This image must be pullable and available for subsequent
	// pulls on later mirrors.
	// This image should be an exact image pin (registry/namespace/name@sha256:<hash>)
	// but is not required to be.
	Catalog string `json:"catalog"`
	// TargetCatalog replaces TargetName and allows for specifying the exact URL of the target
	// catalog, including any path-components (organization, namespace) of the target catalog's location
	// on the disconnected registry.
	// This answer some customers requests regarding restrictions on where images can be placed.
	// The targetCatalog field consists of an optional namespace followed by the target image name,
	// described in extended Backus–Naur form below:
	//     target-catalog = [namespace '/'] target-name
	//     target-name    = path-component
	//     namespace      = path-component ['/' path-component]*
	//     path-component = alpha-numeric [separator alpha-numeric]*
	//     alpha-numeric  = /[a-z0-9]+/
	//     separator      = /[_.]|__|[-]*/
	TargetCatalog string `json:"targetCatalog,omitempty"`
	// TargetTag is the tag the catalog image will be built with. If unset,
	// the catalog will be publish with the provided tag in the Catalog
	// field or a tag calculated from the partial digest.
	TargetTag string `json:"targetTag,omitempty"`
	// Full defines whether all packages within the catalog
	// or specified IncludeConfig will be mirrored or just channel heads.
	Full bool `json:"full,omitempty"`
	// SkipDependencies will not include dependencies
	// of bundles included in the diff if true.
	SkipDependencies bool `json:"skipDependencies,omitempty"`
	// path on disk for a template to use to complete catalogSource custom resource
	// generated by oc-mirror
	TargetCatalogSourceTemplate string `json:"targetCatalogSourceTemplate,omitempty"`
	// Platforms defines one or more OS/Architecture pairs to mirror
	// for multi-architecture catalog and operator images. If empty, mirrors all platforms.
	// Example: [{OS: "linux", Architecture: "amd64"}, {OS: "linux", Architecture: "arm64"}]
	Platforms []InstancePlatformFilter `json:"platforms,omitempty"`
}

// GetUniqueName determines the catalog name that will
// be tracked in the metadata and built. This depends on what fields
// are set between Catalog, TargetName, and TargetTag.
func (o Operator) GetUniqueName() (string, error) {
	return getUniqueNameWithTarget(o.Catalog, o.TargetCatalog, o.TargetTag)
}

// getUniqueNameWithTarget is a shared helper function for computing unique names
// with optional targetPath and targetTag overrides. Used by both Operator and AdditionalImage.
func getUniqueNameWithTarget(sourceName, targetPath, targetTag string) (string, error) {
	imgSpec, err := image.ParseRef(sourceName)
	if err != nil {
		return "", err
	}
	if targetPath == "" && targetTag == "" {
		return imgSpec.Reference, nil
	}

	if targetTag != "" {
		imgSpec.Reference = imgSpec.Name + ":" + targetTag
	}
	if targetPath != "" {
		if IsValidPathComponent(targetPath) {
			imgSpec.Reference = strings.Replace(imgSpec.Reference, imgSpec.PathComponent, targetPath, 1)
		} else {
			return "", fmt.Errorf("invalid target path component %q: should not contain a tag or digest. Expected format is 1 or more path components separated by /, where each path component is a set of alpha-numeric and regexp (?:[._]|__|[-]*). For more, see https://github.com/containers/image/blob/main/docker/reference/regexp.go", targetPath)
		}
	}
	return imgSpec.Reference, nil
}

func IsValidPathComponent(targetCatalog string) bool {
	pathComponentPattern := regexp.MustCompile(`^([a-z0-9]+((?:[._]|__|[-]*)[a-z0-9]+)*)(/([a-z0-9]+((?:[._]|__|[-]*)[a-z0-9]+)*))*$`)
	return pathComponentPattern.MatchString(targetCatalog)
}

// IsHeadsOnly determine if the mode set mirrors only channel heads of all packages in the catalog.
// Channels specified in DiffIncludeConfig will override this setting;
// heads will still be included, but prior versions may also be included.
func (o Operator) IsHeadsOnly() bool {
	return !o.Full
}

func (o Operator) IsFBCOCI() bool {
	return strings.HasPrefix(o.Catalog, consts.OciProtocolTrimmed)
}

// HelmSkipHooks defines which Helm hook templates are skipped when collecting
// images from Helm charts.
type HelmSkipHooks string

const (
	// HelmSkipHooksTest skips test-only hook templates while mirroring
	// lifecycle hooks (e.g. pre-install, post-upgrade). This is the default
	// when SkipHooks is unset.
	HelmSkipHooksTest HelmSkipHooks = "test"
	// HelmSkipHooksNone mirrors images from all hook templates, including test hooks.
	HelmSkipHooksNone HelmSkipHooks = "none"
	// HelmSkipHooksAll skips all hook templates.
	HelmSkipHooksAll HelmSkipHooks = "all"
)

// IsValid reports whether s is empty (unset) or one of the supported values.
func (s HelmSkipHooks) IsValid() bool {
	switch s {
	case "", HelmSkipHooksTest, HelmSkipHooksNone, HelmSkipHooksAll:
		return true
	default:
		return false
	}
}

// Helm defines the configuration for Helm chart download
// and image mirroring
type Helm struct {
	// SkipHooks controls which Helm hook templates are skipped when collecting
	// images from charts. Valid values are "test" (default, skips test-only
	// hooks), "none" (includes all hooks), and "all" (skips all hooks).
	// Can be overridden per chart via Chart.SkipHooks.
	SkipHooks HelmSkipHooks `json:"skipHooks,omitempty"`
	// Repositories are the Helm repositories containing the charts
	Repositories []Repository `json:"repositories,omitempty"`
	// Local is the configuration for locally stored helm charts
	Local []Chart `json:"local,omitempty"`
}

// EffectiveSkipHooks returns the resolved SkipHooks setting for a chart,
// preferring chart-level over helm-level and defaulting to HelmSkipHooksTest.
func (h Helm) EffectiveSkipHooks(chart Chart) HelmSkipHooks {
	if chart.SkipHooks != "" {
		return chart.SkipHooks
	}
	if h.SkipHooks != "" {
		return h.SkipHooks
	}
	return HelmSkipHooksTest
}

// Repository defines the configuration for a Helm repository.
type Repository struct {
	// URL is the url of the Helm repository
	URL string `json:"url"`
	// Name is the name of the Helm repository
	Name string `json:"name"`
	// Charts is a list of charts to pull from the repo
	Charts []Chart `json:"charts"`
}

// Chart is the information an individual Helm chart
type Chart struct {
	// Chart is the chart name as define
	// in the Chart.yaml or in the Helm repo.
	Name string `json:"name"`
	// Version is the chart version as define in the
	// Chart.yaml or in the Helm repo.
	Version string `json:"version,omitempty"`
	// Path defines the path on disk where the
	// chart is stored.
	// This is applicable for a local chart.
	Path string `json:"path,omitempty"`
	// ImagePaths are custom JSON paths for images location
	// in the helm manifest or templates
	ImagePaths []string `json:"imagePaths,omitempty"`
	// Platforms defines one or more OS/Architecture pairs to mirror
	// for multi-architecture images referenced by this chart. If empty, mirrors all platforms.
	// Example: [{OS: "linux", Architecture: "amd64"}, {OS: "linux", Architecture: "arm64"}]
	Platforms []InstancePlatformFilter `json:"platforms,omitempty"`
	// SkipHooks controls which Helm hook templates are skipped for this chart,
	// overriding Helm.SkipHooks when set. Valid values are "test", "none", and "all".
	SkipHooks HelmSkipHooks `json:"skipHooks,omitempty"`
}

// AdditionalImage contains image pull information for additional images,
// including optional target overrides for the mirrored destination.
type AdditionalImage struct {
	// Name of the image. This should be an exact image pin (registry/namespace/name@sha256:<hash>)
	// but is not required to be.
	Name string `json:"name"`
	// TargetRepo replaces the repository path and allows for specifying the exact URL of the target
	// image, including any path-components (organization, namespace) of the target image's location
	// on the disconnected registry.
	// This answers some customers requests regarding restrictions on where images can be placed.
	// The targetRepo field consists of an optional namespace followed by the target image name,
	// described in extended Backus–Naur form below:
	//     target-repo    = [namespace '/'] target-name
	//     target-name    = path-component
	//     namespace      = path-component ['/' path-component]*
	//     path-component = alpha-numeric [separator alpha-numeric]*
	//     alpha-numeric  = /[a-z0-9]+/
	//     separator      = /[_.]|__|[-]*/
	TargetRepo string `json:"targetRepo,omitempty"`
	// TargetTag is the tag the image will be mirrored with. If unset,
	// the image will be mirrored with the provided tag in the Name
	// field or a tag calculated from the partial digest.
	TargetTag string `json:"targetTag,omitempty"`
	// Platforms defines one or more OS/Architecture pairs to mirror
	// for multi-architecture images. If empty, mirrors all platforms.
	// Example: [{OS: "linux", Architecture: "amd64"}, {OS: "linux", Architecture: "arm64"}]
	Platforms []InstancePlatformFilter `json:"platforms,omitempty"`
}

// GetUniqueName determines the image name that will
// be used for mirroring. This depends on what fields
// are set between Name, TargetRepo, and TargetTag.
func (i AdditionalImage) GetUniqueName() (string, error) {
	return getUniqueNameWithTarget(i.Name, i.TargetRepo, i.TargetTag)
}

// BlockedImage contains image information used for excluding images
// from the mirroring process. The Name field is used as a regex pattern
// to match against image references.
type BlockedImage struct {
	Name string `json:"name"`
}

// SampleImage defines the configuration
// for Sample content types.
// Not implemented.
type SampleImage struct {
	Name string `json:"name"`
}
