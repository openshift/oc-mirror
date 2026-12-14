package registriesd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/openshift/oc-mirror/v2/internal/pkg/parser"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareRegistrydCustomDir(t *testing.T) {
	testFolder := t.TempDir()
	expectedCacheRegistryFile := filepath.Join(GetWorkingDirRegistrydConfigPath(testFolder), "localhost:55000.yaml")
	expectedDestRegistryFile := filepath.Join(GetWorkingDirRegistrydConfigPath(testFolder), "mymirror.com.yaml")

	regs := map[string]struct{}{
		"localhost:55000": {},
		"mymirror.com":    {},
	}

	err := PrepareRegistrydCustomDir(testFolder, "", regs)

	assert.NoError(t, err)

	assert.FileExists(t, expectedCacheRegistryFile)
	cfg, err := parser.ParseYamlFile[registryConfiguration](expectedCacheRegistryFile)
	assert.NoError(t, err)
	assert.Contains(t, cfg.Docker, "localhost:55000")
	assert.Equal(t, boolPtr(true), cfg.Docker["localhost:55000"].UseSigstoreAttachments)

	assert.FileExists(t, expectedDestRegistryFile)
	cfg, err = parser.ParseYamlFile[registryConfiguration](expectedDestRegistryFile)
	assert.NoError(t, err)
	assert.Contains(t, cfg.Docker, "mymirror.com")
	assert.Equal(t, boolPtr(true), cfg.Docker["mymirror.com"].UseSigstoreAttachments)
}

func TestGetCustomRegistrydConfigPath(t *testing.T) {
	testFolder := t.TempDir()

	registriesDirPath := GetWorkingDirRegistrydConfigPath(testFolder)

	expectedRegistriesD := filepath.Join(testFolder, "containers/registries.d")
	assert.Equal(t, expectedRegistriesD, registriesDirPath)
}

func TestGetDefaultRegistrydConfigPath(t *testing.T) {
	testHome := t.TempDir()
	t.Setenv("HOME", testHome)

	// When user registries.d doesn't exist, should return system path
	path, err := GetDefaultRegistrydConfigPath()
	assert.NoError(t, err)
	assert.Equal(t, systemRegistriesDirPath, path)

	// When user registries.d exists, should return user path
	expectedUserPath := filepath.Join(testHome, ".config/containers/registries.d")
	err = os.MkdirAll(expectedUserPath, 0o755)
	assert.NoError(t, err)

	path, err = GetDefaultRegistrydConfigPath()
	assert.NoError(t, err)
	assert.Equal(t, expectedUserPath, path)
}

// OCPBUGS-156893: a default-docker that does not set use-sigstore-attachments must still enable
// them, otherwise the sigstore signatures of registries without their own configuration (e.g. the
// release source registry) are silently not copied.
func TestPrepareRegistrydCustomDirDefaultDocker(t *testing.T) {
	const (
		staging       = "file:///var/lib/containers/sigstore"
		cacheRegistry = "localhost:55000"
		otherRegistry = "docker:\n  registry.example.com:\n    lookaside: https://registry.example.com/sigstore\n"
	)

	testCases := []struct {
		name              string
		sourceFiles       map[string]string
		wantFile          string // the only generated file that defines default-docker
		wantDefaultDocker registryNamespace
	}{
		{
			name:              "stock default-docker without settings",
			sourceFiles:       map[string]string{"default.yaml": "# The default locations are built-in.\ndefault-docker:\n"},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "no default-docker",
			sourceFiles:       map[string]string{"registry.example.com.yaml": otherRegistry},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "default.yaml with docker namespaces and no default-docker",
			sourceFiles:       map[string]string{"default.yaml": "default-docker:\n" + otherRegistry},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "lookaside-staging without use-sigstore-attachments",
			sourceFiles:       map[string]string{"default.yaml": "default-docker:\n  lookaside-staging: " + staging + "\n"},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{LookasideStaging: staging, UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "deprecated sigstore-staging without use-sigstore-attachments",
			sourceFiles:       map[string]string{"default.yaml": "default-docker:\n  sigstore-staging: " + staging + "\n"},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{SigStoreStaging: staging, UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "explicit use-sigstore-attachments false is kept",
			sourceFiles:       map[string]string{"default.yaml": "default-docker:\n  lookaside-staging: " + staging + "\n  use-sigstore-attachments: false\n"},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{LookasideStaging: staging, UseSigstoreAttachments: boolPtr(false)},
		},
		{
			name:              "explicit use-sigstore-attachments true is kept",
			sourceFiles:       map[string]string{"default.yaml": "default-docker:\n  lookaside-staging: " + staging + "\n  use-sigstore-attachments: true\n"},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{LookasideStaging: staging, UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name: "default-docker defined in another file than default.yaml",
			sourceFiles: map[string]string{
				"default.yaml": otherRegistry,
				"custom.yaml":  "default-docker:\n  lookaside-staging: " + staging + "\n",
			},
			wantFile:          "custom.yaml",
			wantDefaultDocker: registryNamespace{LookasideStaging: staging, UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "default-docker in a file that containers/image does not read",
			sourceFiles:       map[string]string{"default.yml": "default-docker:\n  use-sigstore-attachments: false\n"},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{UseSigstoreAttachments: boolPtr(true)},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sourceDir := t.TempDir()
			for name, content := range tc.sourceFiles {
				require.NoError(t, os.WriteFile(filepath.Join(sourceDir, name), []byte(content), 0o600))
			}
			workingDir := t.TempDir()

			err := PrepareRegistrydCustomDir(workingDir, sourceDir, map[string]struct{}{cacheRegistry: {}, "default": {}})
			require.NoError(t, err)

			// parse the generated files that containers/image reads
			generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
			entries, err := os.ReadDir(generatedDir)
			require.NoError(t, err)
			generated := map[string]registryConfiguration{}
			for _, entry := range entries {
				if filepath.Ext(entry.Name()) == ".yaml" {
					generated[entry.Name()], err = parser.ParseYamlFile[registryConfiguration](filepath.Join(generatedDir, entry.Name()))
					require.NoError(t, err)
				}
			}

			// containers/image rejects a default-docker defined in more than one file
			var defaultDockerFiles []string
			for name, cfg := range generated {
				if cfg.DefaultDocker != nil {
					defaultDockerFiles = append(defaultDockerFiles, name)
					assert.Equal(t, tc.wantDefaultDocker, *cfg.DefaultDocker, "default-docker in %s", name)
				}
			}
			assert.Equal(t, []string{tc.wantFile}, defaultDockerFiles, "files defining default-docker")

			assert.Equal(t, boolPtr(true), generated[cacheRegistry+".yaml"].Docker[cacheRegistry].UseSigstoreAttachments)

			for name, content := range tc.sourceFiles {
				// the source directory is never modified
				actual, err := os.ReadFile(filepath.Join(sourceDir, name))
				require.NoError(t, err)
				assert.Equal(t, content, string(actual), "source file %s", name)

				// the docker namespaces of the source files are kept in the generated copy
				src, err := parser.ParseYamlFile[registryConfiguration](filepath.Join(sourceDir, name))
				require.NoError(t, err)
				for ns, value := range src.Docker {
					assert.Equal(t, value, generated[name].Docker[ns], "namespace %s in %s", ns, name)
				}
			}
		})
	}
}

// OCPBUGS-156893: enabling the sigstore attachments of default-docker must only change the copy in
// the working-dir, never the user's registries.d files, even when they are symlinks or read-only.
func TestPrepareRegistrydCustomDirKeepsSourceUnchanged(t *testing.T) {
	const defaultDocker = "default-docker:\n  lookaside-staging: file:///var/lib/containers/sigstore\n"

	testCases := []struct {
		name string
		// setup creates the user's files in userDir and returns the registries.d path given to oc-mirror
		setup func(t *testing.T, userDir, workingDir string) string
	}{
		{
			name: "symlinked file",
			setup: func(t *testing.T, userDir, _ string) string {
				sourceDir := t.TempDir()
				require.NoError(t, os.Symlink(filepath.Join(userDir, "default.yaml"), filepath.Join(sourceDir, "default.yaml")))
				return sourceDir
			},
		},
		{
			name: "read-only file",
			setup: func(t *testing.T, userDir, _ string) string {
				require.NoError(t, os.Chmod(filepath.Join(userDir, "default.yaml"), 0o400))
				return userDir
			},
		},
		{
			name: "symlinked registries.d directory",
			setup: func(t *testing.T, userDir, _ string) string {
				link := filepath.Join(t.TempDir(), "registries.d")
				require.NoError(t, os.Symlink(userDir, link))
				return link
			},
		},
		{
			name: "working-dir copy left as a symlink by a previous run",
			setup: func(t *testing.T, userDir, workingDir string) string {
				generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
				require.NoError(t, os.MkdirAll(filepath.Dir(generatedDir), 0o755))
				require.NoError(t, os.Symlink(userDir, generatedDir))
				return userDir
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			userDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(userDir, "default.yaml"), []byte(defaultDocker), 0o600))
			workingDir := t.TempDir()
			registriesDirPath := tc.setup(t, userDir, workingDir)

			// twice: the second run reuses the working-dir of the first one
			for range 2 {
				err := PrepareRegistrydCustomDir(workingDir, registriesDirPath, map[string]struct{}{"localhost:55000": {}, "default": {}})
				require.NoError(t, err)
			}

			userFiles, err := os.ReadDir(userDir)
			require.NoError(t, err)
			require.Len(t, userFiles, 1, "files in the user's registries.d")
			content, err := os.ReadFile(filepath.Join(userDir, "default.yaml"))
			require.NoError(t, err)
			assert.Equal(t, defaultDocker, string(content), "user's default.yaml")

			generated := filepath.Join(GetWorkingDirRegistrydConfigPath(workingDir), "default.yaml")
			info, err := os.Lstat(generated)
			require.NoError(t, err)
			assert.True(t, info.Mode().IsRegular(), "generated default.yaml is a regular file")
			cfg, err := parser.ParseYamlFile[registryConfiguration](generated)
			require.NoError(t, err)
			require.NotNil(t, cfg.DefaultDocker)
			assert.Equal(t, registryNamespace{LookasideStaging: "file:///var/lib/containers/sigstore", UseSigstoreAttachments: boolPtr(true)}, *cfg.DefaultDocker)
		})
	}
}
