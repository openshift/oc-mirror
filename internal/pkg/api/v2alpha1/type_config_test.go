package v2alpha1

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPlatformDeepCopyTargetRepos(t *testing.T) {
	for _, repo := range []string{"", "ocp-release", "openshift4/ocp-release", "team/release_images.v4/release--repo"} {
		t.Run("repo="+repo, func(t *testing.T) {
			platform := Platform{TargetImageRepo: repo, TargetComponentRepo: repo}
			assert.Equal(t, repo, platform.DeepCopy().TargetImageRepo)
			assert.Equal(t, repo, platform.DeepCopy().TargetComponentRepo)
		})
	}
}

func TestPlatformDeepCopyPreservesFields(t *testing.T) {
	platform := Platform{
		TargetImageRepo:     "openshift-release-dev/ocp-release",
		TargetComponentRepo: "openshift-release-dev/ocp-v4.0-art-dev",
		Graph:               true,
		Channels:            []ReleaseChannel{{Name: "stable-4.20"}},
		//nolint:staticcheck // SA1019: ensure deprecated architecture data is still copied
		Architectures:     []string{"amd64"},
		Platforms:         []InstancePlatformFilter{{OS: "linux", Architecture: "arm64"}},
		Release:           "quay.io/release/payload:v1",
		KubeVirtContainer: true,
	}
	copied := platform.DeepCopy()
	assert.Equal(t, platform, copied, "all scalar and slice values must be preserved")
	copied.Channels[0].Name = "changed"
	//nolint:staticcheck // SA1019: verify deprecated architecture slices are independent
	copied.Architectures[0] = "changed"
	copied.Platforms[0].OS = "changed"
	assert.Equal(t, "stable-4.20", platform.Channels[0].Name)
	//nolint:staticcheck // SA1019: verify deprecated architecture slices are independent
	assert.Equal(t, "amd64", platform.Architectures[0])
	assert.Equal(t, "linux", platform.Platforms[0].OS)
}

func TestIsValidPathComponent(t *testing.T) {
	tests := []struct {
		name           string
		targetCatalog  string
		expectedResult bool
	}{
		{
			name:           "Valid path component",
			targetCatalog:  "my-namespace/my-target-name",
			expectedResult: true,
		},
		{
			name:           "Invalid path component - has tag",
			targetCatalog:  "my-namespace/my-target-name:v4.10",
			expectedResult: false,
		},
		{
			name:           "Invalid path component - has digest",
			targetCatalog:  "my-namespace/my-target-name@sha256:v4.10",
			expectedResult: false,
		},
		{
			name:           "Invalid path component with special characters",
			targetCatalog:  "my$namespace/my-target-name",
			expectedResult: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := IsValidPathComponent(test.targetCatalog)
			assert.Equal(t, test.expectedResult, result)
		})
	}
}

func TestGetUniqueNameWithTarget(t *testing.T) {
	type spec struct {
		name       string
		sourceName string
		targetPath string
		targetTag  string
		expected   string
		expError   string
	}

	cases := []spec{
		{
			name:       "Valid/NoTargetPathOrTag",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "",
			targetTag:  "",
			expected:   "registry.io/namespace/image:v1.0",
		},
		{
			name:       "Valid/WithTargetTagOnly",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "",
			targetTag:  "v2.0",
			expected:   "registry.io/namespace/image:v2.0",
		},
		{
			name:       "Valid/WithTargetPathOnly",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "custom-namespace/custom-image",
			targetTag:  "",
			expected:   "registry.io/custom-namespace/custom-image:v1.0",
		},
		{
			name:       "Valid/WithBothTargetPathAndTag",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "custom-namespace/custom-image",
			targetTag:  "v2.0",
			expected:   "registry.io/custom-namespace/custom-image:v2.0",
		},
		{
			name:       "Valid/WithDigest",
			sourceName: "registry.io/namespace/image@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
			targetPath: "",
			targetTag:  "",
			expected:   "registry.io/namespace/image@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
		},
		{
			name:       "Valid/WithDigestAndTargetPath",
			sourceName: "registry.io/namespace/image@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
			targetPath: "new-namespace/new-image",
			targetTag:  "",
			expected:   "registry.io/new-namespace/new-image@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
		},
		{
			name:       "Valid/WithDigestAndTargetTag",
			sourceName: "registry.io/namespace/image@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
			targetPath: "",
			targetTag:  "v1.0",
			expected:   "registry.io/namespace/image:v1.0",
		},
		{
			name:       "Valid/WithDigestAndBothTargetPathAndTag",
			sourceName: "registry.io/namespace/image@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
			targetPath: "new-namespace/new-image",
			targetTag:  "v2.0",
			expected:   "registry.io/new-namespace/new-image:v2.0",
		},
		{
			name:       "Valid/SinglePathComponent",
			sourceName: "registry.io/simple-image:latest",
			targetPath: "new-image",
			targetTag:  "",
			expected:   "registry.io/new-image:latest",
		},
		{
			name:       "Valid/MultiLevelNamespace",
			sourceName: "registry.io/ns1/ns2/image:tag",
			targetPath: "new-ns1/new-ns2/new-ns3/new-image",
			targetTag:  "",
			expected:   "registry.io/new-ns1/new-ns2/new-ns3/new-image:tag",
		},
		{
			name:       "Valid/TargetPathWithDots",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "my.namespace/my.image",
			targetTag:  "",
			expected:   "registry.io/my.namespace/my.image:v1.0",
		},
		{
			name:       "Valid/TargetPathWithUnderscores",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "my_namespace/my_image",
			targetTag:  "",
			expected:   "registry.io/my_namespace/my_image:v1.0",
		},
		{
			name:       "Valid/TargetPathWithDoubleUnderscores",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "my__namespace/my__image",
			targetTag:  "",
			expected:   "registry.io/my__namespace/my__image:v1.0",
		},
		{
			name:       "Valid/TargetPathWithHyphens",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "my-namespace/my-image",
			targetTag:  "",
			expected:   "registry.io/my-namespace/my-image:v1.0",
		},
		{
			name:       "Invalid/TargetPathWithTag",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "custom-namespace/custom-image:v2.0",
			targetTag:  "",
			expError:   "invalid target path component \"custom-namespace/custom-image:v2.0\": should not contain a tag or digest. Expected format is 1 or more path components separated by /, where each path component is a set of alpha-numeric and regexp (?:[._]|__|[-]*). For more, see https://github.com/containers/image/blob/main/docker/reference/regexp.go",
		},
		{
			name:       "Invalid/TargetPathWithDigest",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "custom-namespace/custom-image@sha256:abcd",
			targetTag:  "",
			expError:   "invalid target path component \"custom-namespace/custom-image@sha256:abcd\": should not contain a tag or digest. Expected format is 1 or more path components separated by /, where each path component is a set of alpha-numeric and regexp (?:[._]|__|[-]*). For more, see https://github.com/containers/image/blob/main/docker/reference/regexp.go",
		},
		{
			name:       "Invalid/TargetPathWithInvalidCharacters",
			sourceName: "registry.io/namespace/image:v1.0",
			targetPath: "custom$namespace/custom-image",
			targetTag:  "",
			expError:   "invalid target path component \"custom$namespace/custom-image\": should not contain a tag or digest. Expected format is 1 or more path components separated by /, where each path component is a set of alpha-numeric and regexp (?:[._]|__|[-]*). For more, see https://github.com/containers/image/blob/main/docker/reference/regexp.go",
		},
		{
			name:       "Invalid/MalformedSourceName",
			sourceName: "whatever",
			targetPath: "",
			targetTag:  "",
			expError:   "unable to parse image correctly",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := getUniqueNameWithTarget(c.sourceName, c.targetPath, c.targetTag)
			if c.expError != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), c.expError)
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, c.expected, result)
			}
		})
	}
}

func TestOperatorGetUniqueName(t *testing.T) {
	type spec struct {
		name     string
		operator Operator
		expected string
		expError string
	}

	cases := []spec{
		{
			name: "Valid/CatalogOnly",
			operator: Operator{
				Catalog: "registry.io/namespace/catalog:v1.0",
			},
			expected: "registry.io/namespace/catalog:v1.0",
		},
		{
			name: "Valid/WithTargetCatalog",
			operator: Operator{
				Catalog:       "registry.io/namespace/catalog:v1.0",
				TargetCatalog: "custom-namespace/custom-catalog",
			},
			expected: "registry.io/custom-namespace/custom-catalog:v1.0",
		},
		{
			name: "Valid/WithTargetTag",
			operator: Operator{
				Catalog:   "registry.io/namespace/catalog:v1.0",
				TargetTag: "v2.0",
			},
			expected: "registry.io/namespace/catalog:v2.0",
		},
		{
			name: "Valid/WithBothTargetCatalogAndTag",
			operator: Operator{
				Catalog:       "registry.io/namespace/catalog:v1.0",
				TargetCatalog: "custom-namespace/custom-catalog",
				TargetTag:     "v2.0",
			},
			expected: "registry.io/custom-namespace/custom-catalog:v2.0",
		},
		{
			name: "Invalid/InvalidTargetCatalog",
			operator: Operator{
				Catalog:       "registry.io/namespace/catalog:v1.0",
				TargetCatalog: "invalid:tag",
			},
			expError: "invalid target path component",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := c.operator.GetUniqueName()
			if c.expError != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), c.expError)
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, c.expected, result)
			}
		})
	}
}

func TestAdditionalImageGetUniqueName(t *testing.T) {
	type spec struct {
		name     string
		image    AdditionalImage
		expected string
		expError string
	}

	cases := []spec{
		{
			name: "Valid/ImageNameOnly",
			image: AdditionalImage{
				Name: "registry.io/namespace/image:v1.0",
			},
			expected: "registry.io/namespace/image:v1.0",
		},
		{
			name: "Valid/WithTargetRepo",
			image: AdditionalImage{
				Name:       "registry.io/namespace/image:v1.0",
				TargetRepo: "custom-namespace/custom-image",
			},
			expected: "registry.io/custom-namespace/custom-image:v1.0",
		},
		{
			name: "Valid/WithTargetTag",
			image: AdditionalImage{
				Name:      "registry.io/namespace/image:v1.0",
				TargetTag: "v2.0",
			},
			expected: "registry.io/namespace/image:v2.0",
		},
		{
			name: "Valid/WithBothTargetRepoAndTag",
			image: AdditionalImage{
				Name:       "registry.io/namespace/image:v1.0",
				TargetRepo: "custom-namespace/custom-image",
				TargetTag:  "v2.0",
			},
			expected: "registry.io/custom-namespace/custom-image:v2.0",
		},
		{
			name: "Invalid/InvalidTargetRepo",
			image: AdditionalImage{
				Name:       "registry.io/namespace/image:v1.0",
				TargetRepo: "invalid:tag",
			},
			expError: "invalid target path component",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, err := c.image.GetUniqueName()
			if c.expError != "" {
				if assert.Error(t, err) {
					assert.Contains(t, err.Error(), c.expError)
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, c.expected, result)
			}
		})
	}
}

func TestHelmSkipHooksIsValid(t *testing.T) {
	tests := []struct {
		name  string
		value HelmSkipHooks
		want  bool
	}{
		{name: "empty (unset)", value: "", want: true},
		{name: "test", value: HelmSkipHooksTest, want: true},
		{name: "none", value: HelmSkipHooksNone, want: true},
		{name: "all", value: HelmSkipHooksAll, want: true},
		{name: "invalid string", value: "lifecycle", want: false},
		{name: "wrong case", value: "ALL", want: false},
		{name: "boolean string", value: "true", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.value.IsValid())
		})
	}
}

func TestHelmEffectiveSkipHooks(t *testing.T) {
	tests := []struct {
		name      string
		helmVal   HelmSkipHooks
		chartVal  HelmSkipHooks
		wantValue HelmSkipHooks
	}{
		{name: "both unset defaults to test", helmVal: "", chartVal: "", wantValue: HelmSkipHooksTest},
		{name: "helm set, chart unset inherits helm", helmVal: HelmSkipHooksAll, chartVal: "", wantValue: HelmSkipHooksAll},
		{name: "helm unset, chart set uses chart", helmVal: "", chartVal: HelmSkipHooksNone, wantValue: HelmSkipHooksNone},
		{name: "chart overrides helm", helmVal: HelmSkipHooksAll, chartVal: HelmSkipHooksNone, wantValue: HelmSkipHooksNone},
		{name: "chart overrides helm back to test", helmVal: HelmSkipHooksAll, chartVal: HelmSkipHooksTest, wantValue: HelmSkipHooksTest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := Helm{SkipHooks: tc.helmVal}
			c := Chart{Name: "my-chart", SkipHooks: tc.chartVal}
			assert.Equal(t, tc.wantValue, h.EffectiveSkipHooks(c))
		})
	}
}
