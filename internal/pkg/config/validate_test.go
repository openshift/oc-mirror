package config

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
)

func TestValidate(t *testing.T) {
	type spec struct {
		name     string
		config   *v2alpha1.ImageSetConfiguration
		expError string
	}

	cases := []spec{
		{
			name: "Valid/UniqueCatalogs",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog1:latest",
							},
							{
								Catalog: "test-catalog2:latest",
							},
						},
					},
				},
			},
		},
		{
			name: "Valid/UniqueCatalogsWithTarget",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog:       "test-catalog:latest",
								TargetCatalog: "test1",
							},
							{
								Catalog:       "test-catalog:latest",
								TargetCatalog: "test2",
							},
						},
					},
				},
			},
		},
		{
			name: "Valid/UniqueCatalogsWithTargetCatalogAndTargetTag",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog:       "test-catalog:latest",
								TargetCatalog: "test1",
								TargetTag:     "v1.3",
							},
							{
								Catalog:       "test-catalog:latest",
								TargetCatalog: "test2",
								TargetTag:     "latest",
							},
						},
					},
				},
			},
		},
		{
			name: "Valid/UniqueReleaseChannels",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Platform: v2alpha1.Platform{
							Architectures: []string{v2alpha1.DefaultPlatformArchitecture},
							Channels: []v2alpha1.ReleaseChannel{
								{
									Name: "channel1",
								},
								{
									Name: "channel2",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "Invalid/DuplicateCatalogs",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog:latest",
							},
							{
								Catalog: "test-catalog:latest",
							},
						},
					},
				},
			},
			expError: "invalid configuration: catalog \"test-catalog:latest\": duplicate found in configuration",
		},
		{
			name: "Invalid/DuplicateCatalogsWithTarget",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog:       "test-catalog1:latest",
								TargetCatalog: "test",
							},
							{
								Catalog:       "test-catalog2:latest",
								TargetCatalog: "test",
							},
						},
					},
				},
			},
			expError: "invalid configuration: catalog \"test:latest\": duplicate found in configuration",
		},
		{
			name: "Invalid/CatalogWithTargetCatalogContainsTag",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog:       "test-catalog1:latest",
								TargetCatalog: "test:v1.3",
							},
						},
					},
				},
			},
			expError: "invalid configuration: invalid target path component \"test:v1.3\": should not contain a tag or digest. Expected format is 1 or more path components separated by /, where each path component is a set of alpha-numeric and regexp (?:[._]|__|[-]*). For more, see https://github.com/containers/image/blob/main/docker/reference/regexp.go",
		},
		{
			name: "Invalid/CatalogWithTargetCatalogContainsDigest",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog:       "test-catalog1:latest",
								TargetCatalog: "a/b/test@sha256:45df874",
							},
						},
					},
				},
			},
			expError: "invalid configuration: invalid target path component \"a/b/test@sha256:45df874\": should not contain a tag or digest. Expected format is 1 or more path components separated by /, where each path component is a set of alpha-numeric and regexp (?:[._]|__|[-]*). For more, see https://github.com/containers/image/blob/main/docker/reference/regexp.go",
		},
		{
			name: "Invalid/CatalogFilteringIncorrectChannelVersions",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog1:latest",
								IncludeConfig: v2alpha1.IncludeConfig{
									Packages: []v2alpha1.IncludePackage{
										{
											Name: "operator1",
											Channels: []v2alpha1.IncludeChannel{
												{
													Name: "fast",
													IncludeBundle: v2alpha1.IncludeBundle{
														MaxVersion: "abc",
														MinVersion: "-+?",
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expError: "invalid configuration: [catalog \"test-catalog1:latest\": operator \"operator1\": channel \"fast\": maxVersion \"abc\" must respect semantic versioning notation, catalog \"test-catalog1:latest\": operator \"operator1\": channel \"fast\": minVersion \"-+?\" must respect semantic versioning notation]",
		},
		{
			name: "Invalid/CatalogFilteringIncorrectVersions",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog1:latest",
								IncludeConfig: v2alpha1.IncludeConfig{
									Packages: []v2alpha1.IncludePackage{
										{
											Name: "operator1",
											IncludeBundle: v2alpha1.IncludeBundle{
												MaxVersion: "abc",
												MinVersion: "-+?",
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expError: "invalid configuration: [catalog \"test-catalog1:latest\": operator \"operator1\": maxVersion \"abc\" must respect semantic versioning notation, catalog \"test-catalog1:latest\": operator \"operator1\": minVersion \"-+?\" must respect semantic versioning notation]",
		},
		{
			name: "Invalid/CatalogFilteringByMinVersionAndChannelMaxVersion",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog1:latest",
								IncludeConfig: v2alpha1.IncludeConfig{
									Packages: []v2alpha1.IncludePackage{
										{
											Name: "operator1",
											IncludeBundle: v2alpha1.IncludeBundle{
												MinVersion: "1.2.3",
											},
											Channels: []v2alpha1.IncludeChannel{
												{
													Name: "stable",
													IncludeBundle: v2alpha1.IncludeBundle{
														MaxVersion: "3.2.1",
														MinVersion: "1.1.1",
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expError: "invalid configuration: catalog \"test-catalog1:latest\": operator \"operator1\": mixing both filtering by minVersion/maxVersion and filtering by channel minVersion/maxVersion is not allowed",
		},
		{
			name: "Invalid/DuplicateChannels",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Platform: v2alpha1.Platform{
							Channels: []v2alpha1.ReleaseChannel{
								{
									Name: "channel",
								},
								{
									Name: "channel",
								},
							},
						},
					},
				},
			},
			expError: "invalid configuration: release channel \"channel\": duplicate found in configuration",
		},
		{
			name: "Invalid/DuplicateOperatorPackages",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog1:latest",
								IncludeConfig: v2alpha1.IncludeConfig{
									Packages: []v2alpha1.IncludePackage{
										{
											Name:           "package1",
											DefaultChannel: "stable",
										},
										{
											Name:           "package1",
											DefaultChannel: "fast",
										},
										{
											Name: "package2",
										},
									},
								},
							},
						},
					},
				},
			},
			expError: `invalid configuration: catalog "test-catalog1:latest": duplicate package entry "package1"`,
		},
		{
			name: "Valid/BlockedImagesWithValidRegex",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						BlockedImages: []v2alpha1.BlockedImage{
							{Name: "registry/namespace/image@sha256:.*"},
							{Name: "registry\\.example\\.com/.*"},
						},
					},
				},
			},
		},
		{
			name: "Invalid/BlockedImageWithMalformedRegex",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						BlockedImages: []v2alpha1.BlockedImage{
							{Name: "[invalid"},
						},
					},
				},
			},
			expError: `invalid configuration: blocked image "[invalid": invalid regular expression: error parsing regexp: missing closing ]: ` + "`[invalid`",
		},
		{
			name: "Invalid/DuplicateOperatorPackageChannels",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Operators: []v2alpha1.Operator{
							{
								Catalog: "test-catalog1:latest",
								IncludeConfig: v2alpha1.IncludeConfig{
									Packages: []v2alpha1.IncludePackage{
										{
											Name:           "package1",
											DefaultChannel: "stable",
											Channels: []v2alpha1.IncludeChannel{
												{
													Name: "channel1",
													IncludeBundle: v2alpha1.IncludeBundle{
														MinVersion: "1.1.1",
													},
												},
												{
													Name: "channel1",
													IncludeBundle: v2alpha1.IncludeBundle{
														MaxVersion: "2.2.2",
													},
												},
												{
													Name: "channel2",
													IncludeBundle: v2alpha1.IncludeBundle{
														MinVersion: "1.1.1",
														MaxVersion: "2.2.2",
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expError: `invalid configuration: catalog "test-catalog1:latest": operator "package1": duplicate channel entry "channel1"`,
		},
		{
			name: "Valid/HelmSkipHooks",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Helm: v2alpha1.Helm{
							SkipHooks: v2alpha1.HelmSkipHooksTest,
							Local: []v2alpha1.Chart{
								{Name: "local-none", Path: "/tmp/a.tgz", SkipHooks: v2alpha1.HelmSkipHooksNone},
								{Name: "local-unset", Path: "/tmp/b.tgz"},
							},
							Repositories: []v2alpha1.Repository{
								{
									Name: "my-repo",
									URL:  "https://example.com/charts",
									Charts: []v2alpha1.Chart{
										{Name: "chart-all", Version: "1.0.0", SkipHooks: v2alpha1.HelmSkipHooksAll},
										{Name: "chart-test", Version: "1.0.0", SkipHooks: v2alpha1.HelmSkipHooksTest},
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "Invalid/HelmSkipHooksGlobal",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Helm: v2alpha1.Helm{
							SkipHooks: "invalid",
						},
					},
				},
			},
			expError: `invalid configuration: helm: invalid skipHooks value "invalid": must be one of "test", "none", or "all"`,
		},
		{
			name: "Invalid/HelmSkipHooksLocalChart",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Helm: v2alpha1.Helm{
							Local: []v2alpha1.Chart{
								{Name: "my-local", Path: "/tmp/a.tgz", SkipHooks: "bad"},
							},
						},
					},
				},
			},
			expError: `invalid configuration: helm: local chart "my-local": invalid skipHooks value "bad": must be one of "test", "none", or "all"`,
		},
		{
			name: "Invalid/HelmSkipHooksRepoChart",
			config: &v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Helm: v2alpha1.Helm{
							Repositories: []v2alpha1.Repository{
								{
									Name: "my-repo",
									URL:  "https://example.com/charts",
									Charts: []v2alpha1.Chart{
										{Name: "my-chart", Version: "1.0.0", SkipHooks: "lifecycle"},
									},
								},
							},
						},
					},
				},
			},
			expError: `invalid configuration: helm: repository "my-repo": chart "my-chart": invalid skipHooks value "lifecycle": must be one of "test", "none", or "all"`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.config)
			if c.expError != "" {
				require.EqualError(t, err, c.expError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateDeleteHelmSkipHooks(t *testing.T) {
	tests := []struct {
		name     string
		helm     v2alpha1.Helm
		expError string
	}{
		{
			name: "Valid/AllLevels",
			helm: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksAll,
				Local: []v2alpha1.Chart{
					{Name: "local-chart", Path: "/tmp/a.tgz", SkipHooks: v2alpha1.HelmSkipHooksNone},
				},
				Repositories: []v2alpha1.Repository{
					{
						Name: "repo",
						URL:  "https://example.com/charts",
						Charts: []v2alpha1.Chart{
							{Name: "repo-chart", Version: "1.0.0", SkipHooks: v2alpha1.HelmSkipHooksTest},
						},
					},
				},
			},
		},
		{
			name: "Invalid/HelmLevel",
			helm: v2alpha1.Helm{
				SkipHooks: "bogus",
			},
			expError: `invalid configuration: helm: invalid skipHooks value "bogus": must be one of "test", "none", or "all"`,
		},
		{
			name: "Invalid/RepoChartLevel",
			helm: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{
						Name: "repo",
						URL:  "https://example.com/charts",
						Charts: []v2alpha1.Chart{
							{Name: "repo-chart", Version: "1.0.0", SkipHooks: "bogus"},
						},
					},
				},
			},
			expError: `invalid configuration: helm: repository "repo": chart "repo-chart": invalid skipHooks value "bogus": must be one of "test", "none", or "all"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &v2alpha1.DeleteImageSetConfiguration{
				DeleteImageSetConfigurationSpec: v2alpha1.DeleteImageSetConfigurationSpec{
					Delete: v2alpha1.Delete{Helm: tc.helm},
				},
			}
			err := ValidateDelete(cfg)
			if tc.expError != "" {
				require.EqualError(t, err, tc.expError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
