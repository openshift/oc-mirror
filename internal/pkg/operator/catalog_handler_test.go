package operator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/operator-framework/operator-registry/alpha/declcfg"
	"github.com/stretchr/testify/assert"

	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
	"github.com/openshift/oc-mirror/v2/internal/pkg/image"
	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/openshift/oc-mirror/v2/internal/pkg/mirror"
)

func TestRelatedImagesFromCatalog(t *testing.T) {
	type testCase struct {
		caseName        string
		cfg             *declcfg.DeclarativeConfig
		expectedBundles []string
		expectedError   error
	}

	testCases := []testCase{
		{
			caseName:        "fail scenario - no related images found",
			cfg:             &declcfg.DeclarativeConfig{Packages: []declcfg.Package{{Name: "netscaler-operator"}}},
			expectedBundles: []string{},
			expectedError:   errors.New("no related images found"),
		},
	}

	handler := &CatalogHandler{Log: clog.New("debug")}

	for _, testCase := range testCases {
		t.Run(testCase.caseName, func(t *testing.T) {
			copyImageSchemaMap := &v2alpha1.CopyImageSchemaMap{OperatorsByImage: make(map[string]map[string]struct{}), BundlesByImage: make(map[string]map[string]string)}
			res, err := handler.getRelatedImagesFromCatalog(testCase.cfg, copyImageSchemaMap)
			if testCase.expectedError != nil {
				assert.EqualError(t, err, testCase.expectedError.Error())
			} else {
				assert.NoError(t, err)
				assert.Len(t, testCase.expectedBundles, len(res), "the number of expected bundles is different from the one returned")
			}
		})
	}
}

// warnRecorder records the warning messages logged through it.
type warnRecorder struct {
	clog.PluggableLoggerInterface
	warnings []string
}

func (l *warnRecorder) Warn(msg string, args ...interface{}) {
	l.warnings = append(l.warnings, fmt.Sprintf(msg, args...))
}

// OCPBUGS-159896: opm and OLM accept bundles with related images whose image is empty,
// for example from optional RELATED_IMAGE_* variables left unset. Those entries are
// skipped with a warning instead of rejecting the whole bundle.
func TestRelatedImagesFromCatalogEmptyImages(t *testing.T) {
	const (
		pkgName    = "foo"
		bundleName = "foo.v1.0.0"
		bundleImg  = "registry.example.com/foo/foo-bundle@sha256:1111111111111111111111111111111111111111111111111111111111111111"
		operandA   = "registry.example.com/foo/operand-a@sha256:2222222222222222222222222222222222222222222222222222222222222222"
		operandB   = "registry.example.com/foo/operand-b:v1.0.0"
	)
	bundleRelatedImage := v2alpha1.RelatedImage{Name: "", Image: bundleImg, Type: v2alpha1.TypeOperatorBundle}
	operandARelatedImage := v2alpha1.RelatedImage{Name: "operand-a", Image: operandA, Type: v2alpha1.TypeOperatorRelatedImage}
	operandBRelatedImage := v2alpha1.RelatedImage{Name: "operand-b", Image: operandB, Type: v2alpha1.TypeOperatorRelatedImage}

	type testCase struct {
		caseName      string
		relatedImages []declcfg.RelatedImage
		// expectedImages are the images returned for the bundle, nil when the bundle is rejected
		expectedImages []v2alpha1.RelatedImage
		// expectedSkipped are the names of the related images reported as skipped, in order
		expectedSkipped []string
		// expectedErrors are substrings of the returned error, nil when no error is expected
		expectedErrors []string
	}

	testCases := []testCase{
		{
			caseName: "empty and whitespace-only related images are skipped, the rest of the bundle is kept",
			relatedImages: []declcfg.RelatedImage{
				{Name: "", Image: bundleImg},
				{Name: "operand-a", Image: operandA},
				{Name: "optional-empty", Image: ""},
				{Name: "operand-b", Image: operandB},
				{Name: "optional-blank", Image: "   "},
				{Name: "optional-tab", Image: "\t\n"},
				{Name: "", Image: ""},
			},
			expectedImages:  []v2alpha1.RelatedImage{bundleRelatedImage, operandARelatedImage, operandBRelatedImage},
			expectedSkipped: []string{"optional-empty", "optional-blank", "optional-tab", ""},
		},
		{
			caseName: "the bundle image listed with an empty name is kept when its only other related image is empty",
			relatedImages: []declcfg.RelatedImage{
				{Name: "", Image: bundleImg},
				{Name: "optional", Image: ""},
			},
			expectedImages:  []v2alpha1.RelatedImage{bundleRelatedImage},
			expectedSkipped: []string{"optional"},
		},
		{
			// The bundle image is only collected when the bundle lists it as a related image
			// (OCPBUGS-132865): skipping an empty related image does not change that.
			caseName: "a bundle that does not list its bundle image keeps only its listed valid related images",
			relatedImages: []declcfg.RelatedImage{
				{Name: "operand-a", Image: operandA},
				{Name: "optional", Image: ""},
			},
			expectedImages:  []v2alpha1.RelatedImage{operandARelatedImage},
			expectedSkipped: []string{"optional"},
		},
		{
			caseName: "valid related images only - unchanged, no warnings",
			relatedImages: []declcfg.RelatedImage{
				{Name: "", Image: bundleImg},
				{Name: "operand-a", Image: operandA},
				{Name: "operand-b", Image: operandB},
			},
			expectedImages: []v2alpha1.RelatedImage{bundleRelatedImage, operandARelatedImage, operandBRelatedImage},
		},
		{
			caseName: "a non-empty image with surrounding whitespace is not trimmed",
			relatedImages: []declcfg.RelatedImage{
				{Name: "", Image: bundleImg},
				{Name: "padded", Image: " " + operandB + " "},
			},
			expectedImages: []v2alpha1.RelatedImage{
				bundleRelatedImage,
				{Name: "padded", Image: " " + operandB + " ", Type: v2alpha1.TypeOperatorRelatedImage},
			},
		},
		{
			caseName: "an oci related image still rejects the bundle",
			relatedImages: []declcfg.RelatedImage{
				{Name: "", Image: bundleImg},
				{Name: "optional", Image: ""},
				{Name: "operand", Image: "oci:///tmp/operand"},
			},
			expectedSkipped: []string{"optional"},
			expectedErrors:  []string{"'oci' is not supported in operator catalogs", "no related images found"},
		},
		{
			caseName: "a related image without tag or digest still rejects the bundle",
			relatedImages: []declcfg.RelatedImage{
				{Name: "", Image: bundleImg},
				{Name: "operand", Image: "registry.example.com/foo/operand-missing-tag"},
			},
			expectedErrors: []string{"tag and digest are empty", "no related images found"},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.caseName, func(t *testing.T) {
			recorder := &warnRecorder{PluggableLoggerInterface: clog.New("error")}
			handler := CatalogHandler{Log: recorder}
			cfg := &declcfg.DeclarativeConfig{Bundles: []declcfg.Bundle{{
				Name:          bundleName,
				Package:       pkgName,
				Image:         bundleImg,
				RelatedImages: testCase.relatedImages,
			}}}
			copyImageSchemaMap := &v2alpha1.CopyImageSchemaMap{OperatorsByImage: make(map[string]map[string]struct{}), BundlesByImage: make(map[string]map[string]string)}

			res, err := handler.getRelatedImagesFromCatalog(cfg, copyImageSchemaMap)

			if testCase.expectedErrors == nil {
				assert.NoError(t, err)
			} else {
				for _, expectedError := range testCase.expectedErrors {
					assert.ErrorContains(t, err, expectedError)
				}
			}

			rejected := testCase.expectedImages == nil
			if rejected {
				assert.NotContains(t, res, bundleName, "the bundle should be rejected")
			} else {
				assert.Contains(t, res, bundleName, "the bundle should be kept")
				assert.ElementsMatch(t, testCase.expectedImages, res[bundleName])

				// Every returned image, and only those, is recorded for the operator and the bundle.
				expectedOperators := make(map[string]map[string]struct{})
				expectedBundles := make(map[string]map[string]string)
				for _, ri := range testCase.expectedImages {
					expectedOperators[consts.DockerProtocol+ri.Image] = map[string]struct{}{pkgName: {}}
					expectedBundles[consts.DockerProtocol+ri.Image] = map[string]string{bundleImg: bundleName}
				}
				assert.Equal(t, expectedOperators, copyImageSchemaMap.OperatorsByImage)
				assert.Equal(t, expectedBundles, copyImageSchemaMap.BundlesByImage)
			}
			assertNoEmptyImageRecorded(t, copyImageSchemaMap)
			assertSkipWarnings(t, recorder.warnings, testCase.expectedSkipped, rejected, bundleName, pkgName)
		})
	}
}

// assertNoEmptyImageRecorded checks that no empty image reference was recorded in the CopyImageSchemaMap.
func assertNoEmptyImageRecorded(t *testing.T, copyImageSchemaMap *v2alpha1.CopyImageSchemaMap) {
	t.Helper()
	keys := slices.Collect(maps.Keys(copyImageSchemaMap.OperatorsByImage))
	keys = slices.AppendSeq(keys, maps.Keys(copyImageSchemaMap.BundlesByImage))
	for _, key := range keys {
		assert.NotEmpty(t, strings.TrimSpace(strings.TrimPrefix(key, consts.DockerProtocol)), "an empty image was recorded")
	}
}

// assertSkipWarnings checks that there is one warning per skipped related image, in order, followed by
// the warning for the bundle when it is rejected.
func assertSkipWarnings(t *testing.T, warnings, skipped []string, rejected bool, bundleName, pkgName string) {
	t.Helper()
	expectedWarnings := len(skipped)
	if rejected {
		expectedWarnings++
	}
	if !assert.Len(t, warnings, expectedWarnings) {
		return
	}
	for i, name := range skipped {
		assert.Contains(t, warnings[i], fmt.Sprintf("related image %q", name))
		assert.Contains(t, warnings[i], fmt.Sprintf("bundle %s of operator %s", bundleName, pkgName))
	}
	if rejected {
		assert.Contains(t, warnings[expectedWarnings-1], "SKIPPING bundle "+bundleName)
	}
}

func TestFilterCatalog(t *testing.T) {
	type testCase struct {
		caseName        string
		cfg             v2alpha1.Operator
		expectedBundles []string
		expectedError   error
	}

	testCases := []testCase{
		{
			caseName: "only catalog (no filtering) - only heads of all channels - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{},
			},
			expectedBundles: []string{
				"3scale-operator.v0.11.0-mas",
				"devworkspace-operator.v0.19.1-0.1682321189.p",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "only catalog with full: true - all bundles of all channels of the specified catalog - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{},
				Full:          true,
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.0",
				"3scale-operator.v0.8.0-0.1634606167.p",
				"3scale-operator.v0.8.1",
				"3scale-operator.v0.8.2",
				"3scale-operator.v0.8.3",
				"3scale-operator.v0.8.3-0.1645735250.p",
				"3scale-operator.v0.8.3-0.1646619125.p",
				"3scale-operator.v0.8.3-0.1646742992.p",
				"3scale-operator.v0.8.3-0.1649688682.p",
				"3scale-operator.v0.8.4",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"3scale-operator.v0.9.0",
				"3scale-operator.v0.9.1",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.10.0-mas",
				"3scale-operator.v0.11.0-mas",
				"devworkspace-operator.v0.9.0",
				"devworkspace-operator.v0.10.0",
				"devworkspace-operator.v0.11.0",
				"devworkspace-operator.v0.12.0",
				"devworkspace-operator.v0.13.0",
				"devworkspace-operator.v0.14.1",
				"devworkspace-operator.v0.15.2",
				"devworkspace-operator.v0.15.2-0.1661828401.p",
				"devworkspace-operator.v0.16.0",
				"devworkspace-operator.v0.16.0-0.1666668361.p",
				"devworkspace-operator.v0.17.0",
				"devworkspace-operator.v0.18.1",
				"devworkspace-operator.v0.18.1-0.1675929565.p",
				"devworkspace-operator.v0.19.1",
				"devworkspace-operator.v0.19.1-0.1679521112.p",
				"devworkspace-operator.v0.19.1-0.1682321189.p",
				"jaeger-operator.v1.30.2",
				"jaeger-operator.v1.34.1-5",
				"jaeger-operator.v1.42.0-5",
				"jaeger-operator.v1.42.0-5-0.1687199951.p",
				"jaeger-operator.v1.47.1-5",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "packages with no Min Max version (no channels) - 1 bundle, corresponding to the head version of any channel for selected packages - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
						},
						{
							Name: "devworkspace-operator",
						},
						{
							Name: "jaeger-product",
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.11.0-mas",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"devworkspace-operator.v0.19.1-0.1682321189.p",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "packages with full: true (no channels) - all bundles of all channels for the packages specified - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
						},
						{
							Name: "devworkspace-operator",
						},
						{
							Name: "jaeger-product",
						},
					},
				},
				Full: true,
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.0",
				"3scale-operator.v0.8.0-0.1634606167.p",
				"3scale-operator.v0.8.1",
				"3scale-operator.v0.8.2",
				"3scale-operator.v0.8.3",
				"3scale-operator.v0.8.3-0.1645735250.p",
				"3scale-operator.v0.8.3-0.1646619125.p",
				"3scale-operator.v0.8.3-0.1646742992.p",
				"3scale-operator.v0.8.3-0.1649688682.p",
				"3scale-operator.v0.8.4",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"3scale-operator.v0.9.0",
				"3scale-operator.v0.9.1",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.10.0-mas",
				"3scale-operator.v0.11.0-mas",
				"devworkspace-operator.v0.9.0",
				"devworkspace-operator.v0.10.0",
				"devworkspace-operator.v0.11.0",
				"devworkspace-operator.v0.12.0",
				"devworkspace-operator.v0.13.0",
				"devworkspace-operator.v0.14.1",
				"devworkspace-operator.v0.15.2",
				"devworkspace-operator.v0.15.2-0.1661828401.p",
				"devworkspace-operator.v0.16.0",
				"devworkspace-operator.v0.16.0-0.1666668361.p",
				"devworkspace-operator.v0.17.0",
				"devworkspace-operator.v0.18.1",
				"devworkspace-operator.v0.18.1-0.1675929565.p",
				"devworkspace-operator.v0.19.1",
				"devworkspace-operator.v0.19.1-0.1679521112.p",
				"devworkspace-operator.v0.19.1-0.1682321189.p",
				"jaeger-operator.v1.30.2",
				"jaeger-operator.v1.34.1-5",
				"jaeger-operator.v1.42.0-5",
				"jaeger-operator.v1.42.0-5-0.1687199951.p",
				"jaeger-operator.v1.47.1-5",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "packages with minVersion only (no channels) - all bundles in the default channel, from minVersion, up to channel head for that package (not relying of shortest path from upgrade graph) - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
						},
						{
							Name:          "devworkspace-operator",
							IncludeBundle: v2alpha1.IncludeBundle{MinVersion: "0.18.1"},
						},
						{
							Name: "jaeger-product",
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.11.0-mas",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"devworkspace-operator.v0.18.1",
				"devworkspace-operator.v0.18.1-0.1675929565.p",
				"devworkspace-operator.v0.19.1",
				"devworkspace-operator.v0.19.1-0.1679521112.p",
				"devworkspace-operator.v0.19.1-0.1682321189.p",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "packages with maxVersion only (no channels) - all bundles in the default channel, that are lower than maxVersion for each package - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
						},
						{
							Name:          "devworkspace-operator",
							IncludeBundle: v2alpha1.IncludeBundle{MaxVersion: "0.18.1"},
						},
						{
							Name: "jaeger-product",
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.11.0-mas",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"devworkspace-operator.v0.9.0",
				"devworkspace-operator.v0.10.0",
				"devworkspace-operator.v0.11.0",
				"devworkspace-operator.v0.12.0",
				"devworkspace-operator.v0.13.0",
				"devworkspace-operator.v0.14.1",
				"devworkspace-operator.v0.15.2",
				"devworkspace-operator.v0.15.2-0.1661828401.p",
				"devworkspace-operator.v0.16.0",
				"devworkspace-operator.v0.16.0-0.1666668361.p",
				"devworkspace-operator.v0.17.0",
				"devworkspace-operator.v0.18.1",
				"devworkspace-operator.v0.18.1-0.1675929565.p",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "packages with minVersion and maxVersion (no channels) - all bundles in the default channel, between minVersion and maxVersion for that package. Head of channel is not included, even if multiple channels are included in the filtering - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
						},
						{
							Name: "devworkspace-operator",
							IncludeBundle: v2alpha1.IncludeBundle{
								MinVersion: "0.16.0",
								MaxVersion: "0.17.0",
							},
						},
						{
							Name: "jaeger-product",
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.11.0-mas",
				"3scale-operator.v0.9.1-0.1664967752.p",
				"3scale-operator.v0.8.4-0.1655690146.p",
				"devworkspace-operator.v0.16.0",
				"devworkspace-operator.v0.16.0-0.1666668361.p",
				"devworkspace-operator.v0.17.0",
				"jaeger-operator.v1.51.0-1",
			},
		},
		{
			caseName: "packages with minVersion only (with channels) - within the selected channel of that package, all version starting minVersion up to channel head (not relying of shortest path from upgrade graph) - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name:           "3scale-operator",
							DefaultChannel: "threescale-2.11",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name:          "threescale-2.11",
									IncludeBundle: v2alpha1.IncludeBundle{MinVersion: "0.8.3"},
								},
							},
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.3",
				"3scale-operator.v0.8.3-0.1645735250.p",
				"3scale-operator.v0.8.3-0.1646619125.p",
				"3scale-operator.v0.8.3-0.1646742992.p",
				"3scale-operator.v0.8.3-0.1649688682.p",
				"3scale-operator.v0.8.4",
				"3scale-operator.v0.8.4-0.1655690146.p",
			},
		},
		{
			caseName: "packages with channel name only - head bundle for the selected channel of that package - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name:           "3scale-operator",
							DefaultChannel: "threescale-2.11",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name: "threescale-2.11",
								},
							},
						},
						{
							Name:           "devworkspace-operator",
							DefaultChannel: "fast",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name: "fast",
								},
							},
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.4-0.1655690146.p",
				"devworkspace-operator.v0.19.1-0.1682321189.p",
			},
		},
		{
			caseName: "packages with multiple channels - head bundle for the each selected channel of that package - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name: "threescale-2.11",
								},
								{
									Name: "threescale-mas",
								},
							},
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.4-0.1655690146.p",
				"3scale-operator.v0.11.0-mas",
			},
		},
		{
			caseName: "packages with maxVersion only (with channels) - within the selected channel of that package, all versions up to maxVersion (not relying of shortest path from upgrade graph): Head of channel is not included, even if multiple channels are included in the filtering - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name:           "3scale-operator",
							DefaultChannel: "threescale-2.11",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name:          "threescale-2.11",
									IncludeBundle: v2alpha1.IncludeBundle{MaxVersion: "0.8.2"},
								},
							},
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.0",
				"3scale-operator.v0.8.0-0.1634606167.p",
				"3scale-operator.v0.8.1",
				"3scale-operator.v0.8.2",
			},
		},
		{
			caseName: "packages with minVersion and maxVersion (with channels) - within the selected channel of that package, all versions between minVersion and maxVersion (not relying of shortest path from upgrade graph): Head of channel is not included, even if multiple channels are included in the filtering - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name:           "3scale-operator",
							DefaultChannel: "threescale-2.11",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name:          "threescale-2.11",
									IncludeBundle: v2alpha1.IncludeBundle{MinVersion: "0.8.1", MaxVersion: "0.8.3"},
								},
							},
						},
					},
				},
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.1",
				"3scale-operator.v0.8.2",
				"3scale-operator.v0.8.3",
				"3scale-operator.v0.8.3-0.1645735250.p",
				"3scale-operator.v0.8.3-0.1646619125.p",
				"3scale-operator.v0.8.3-0.1646742992.p",
				"3scale-operator.v0.8.3-0.1649688682.p",
			},
		},
		{
			caseName: "packages with Full:true (with channels) - all bundles for the packages and channels specified - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name:           "3scale-operator",
							DefaultChannel: "threescale-2.11",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name: "threescale-2.11",
								},
							},
						},
					},
				},
				Full: true,
			},
			expectedBundles: []string{
				"3scale-operator.v0.8.0",
				"3scale-operator.v0.8.0-0.1634606167.p",
				"3scale-operator.v0.8.1",
				"3scale-operator.v0.8.2",
				"3scale-operator.v0.8.3",
				"3scale-operator.v0.8.3-0.1645735250.p",
				"3scale-operator.v0.8.3-0.1646619125.p",
				"3scale-operator.v0.8.3-0.1646742992.p",
				"3scale-operator.v0.8.3-0.1649688682.p",
				"3scale-operator.v0.8.4",
				"3scale-operator.v0.8.4-0.1655690146.p",
			},
		},
		{
			caseName: "packages with MinVersion MaxVersion with channels - Error: filtering by channel and by package min max should not be allowed - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name:           "3scale-operator",
							DefaultChannel: "threescale-2.11",
							Channels: []v2alpha1.IncludeChannel{
								{
									Name:          "threescale-2.11",
									IncludeBundle: v2alpha1.IncludeBundle{MinVersion: "1.2.3"},
								},
							},
							IncludeBundle: v2alpha1.IncludeBundle{
								MinVersion: "0.8.0",
								MaxVersion: "0.8.1",
							},
						},
					},
				},
			},
			expectedBundles: []string{},
			expectedError:   errors.New("failed to validate catalog filter: package \"3scale-operator\" at index [0] is invalid: package specifies a VersionRange, while channel \"threescale-2.11\" at index [0] equally specifies one: package.VersionRange and channel.VersionRange are exclusive"),
		},
		{
			caseName: "packages with full:true and min OR max version under packages - Error: filtering using full:true and min or max version is not allowed - should pass",
			cfg: v2alpha1.Operator{
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
							IncludeBundle: v2alpha1.IncludeBundle{
								MinVersion: "0.8.0",
								MaxVersion: "0.8.1",
							},
						},
					},
				},
				Full: true,
			},
			expectedBundles: []string{},
			expectedError:   errors.New("failed to filter catalog: full: true cannot be mixed with versionRange"),
		},
		{
			caseName: "package not found - logs warning - should pass",
			cfg: v2alpha1.Operator{
				Catalog: "registry.redhat.io/redhat/redhat-operator-index:v4.16",
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "chocolate-factory-operator",
							IncludeBundle: v2alpha1.IncludeBundle{
								MinVersion: "0.8.0",
								MaxVersion: "0.8.1",
							},
						},
					},
				},
			},
			expectedBundles: []string{},
			expectedError:   nil,
		},
		{
			caseName: "filtering comes back empty - logs warning - should pass",
			cfg: v2alpha1.Operator{
				Catalog: "registry.redhat.io/redhat/redhat-operator-index:v4.16",
				IncludeConfig: v2alpha1.IncludeConfig{
					Packages: []v2alpha1.IncludePackage{
						{
							Name: "3scale-operator",
							IncludeBundle: v2alpha1.IncludeBundle{
								MinVersion: "77.77.77",
								MaxVersion: "77.77.77",
							},
						},
					},
				},
			},

			expectedBundles: []string{},
			expectedError:   errors.New("failed to filter catalog: error finding specific bundle: specific version 77.77.77 not found in bundles"),
		},
	}

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer func() {
		log.SetOutput(os.Stderr)
	}()

	log := clog.New("debug")
	handler := &CatalogHandler{Log: log}

	for _, testCase := range testCases {
		t.Run(testCase.caseName, func(t *testing.T) {
			dc, err := handler.GetDeclarativeConfig(t.Context(), filepath.Join(consts.TestFolder, "configs"))
			assert.NoError(t, err)
			res, err := filterCatalog(context.TODO(), *dc, testCase.cfg)
			if testCase.expectedError != nil {
				assert.EqualError(t, err, testCase.expectedError.Error())
			} else {
				assert.NoError(t, err)
				assert.Len(t, testCase.expectedBundles, len(res.Bundles))

				allPresent := true
				for _, val := range testCase.expectedBundles {
					if !slices.ContainsFunc(res.Bundles, func(b declcfg.Bundle) bool {
						return b.Name == val
					}) {
						allPresent = false
						break
					}
				}
				assert.True(t, allPresent, "Not all expected bundles are present in the result")
			}
		})
	}
}

type securePolicyRecordingMirror struct {
	SecurePolicyAtRun bool
	RunCalled         bool
}

func (m *securePolicyRecordingMirror) Run(ctx context.Context, src, dest string, mode mirror.Mode, opts *mirror.CopyOptions) error {
	m.RunCalled = true
	if opts.Global != nil {
		m.SecurePolicyAtRun = opts.Global.SecurePolicy
	}
	return nil
}

func (m *securePolicyRecordingMirror) Check(ctx context.Context, imageName string, opts *mirror.CopyOptions, asCopySrc bool) (bool, error) {
	return true, nil
}

func TestEnsureCatalogInOCIFormatDoesNotMutateSharedSecurePolicy(t *testing.T) {
	log := clog.New("trace")
	tempDir := t.TempDir()

	global := &mirror.GlobalOptions{
		SecurePolicy: true,
		WorkingDir:   filepath.Join(tempDir, "working-dir"),
	}

	_, sharedOpts := mirror.SharedImageFlags()
	_, deprecatedTLSVerifyOpt := mirror.DeprecatedTLSVerifyFlags()
	_, retryOpts := mirror.RetryFlags()
	_, srcOpts := mirror.ImageSrcFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "src-", "screds")
	_, destOpts := mirror.ImageDestFlags(global, sharedOpts, deprecatedTLSVerifyOpt, "dest-", "dcreds")

	recordingMirror := &securePolicyRecordingMirror{}
	handler := CatalogHandler{
		Log:    log,
		Mirror: recordingMirror,
	}

	opts := mirror.CopyOptions{
		Global:              global,
		DeprecatedTLSVerify: deprecatedTLSVerifyOpt,
		SrcImage:            srcOpts,
		DestImage:           destOpts,
		RetryOpts:           retryOpts,
		Mode:                mirror.MirrorToDisk,
		LocalStorageFQDN:    "localhost:9999",
	}

	imgSpec, err := image.ParseRef("docker://registry.example.com/catalog:v1.0")
	assert.NoError(t, err)

	imageIndexDir := filepath.Join(tempDir, "working-dir", operatorCatalogsDir, "catalog", "abc123")
	err = handler.EnsureCatalogInOCIFormat(context.Background(), imgSpec, "registry.example.com/catalog:v1.0", imageIndexDir, opts)
	assert.NoError(t, err)
	assert.True(t, recordingMirror.RunCalled, "Mirror.Run should be called for docker:// catalog")
	assert.False(t, recordingMirror.SecurePolicyAtRun, "local copy passed to Mirror.Run should have SecurePolicy=false")
	assert.True(t, global.SecurePolicy, "shared GlobalOptions.SecurePolicy must remain true after EnsureCatalogInOCIFormat")
}
