package registriesd

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.podman.io/image/v5/docker"
	"go.podman.io/image/v5/types"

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
			name: "working-dir file left as a symlink to the user's file by a previous run",
			setup: func(t *testing.T, userDir, workingDir string) string {
				generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
				require.NoError(t, os.MkdirAll(generatedDir, 0o755))
				require.NoError(t, os.Symlink(filepath.Join(userDir, "default.yaml"), filepath.Join(generatedDir, "default.yaml")))
				return userDir
			},
		},
		{
			name: "working-dir file left read-only by a previous run",
			setup: func(t *testing.T, userDir, workingDir string) string {
				generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
				require.NoError(t, os.MkdirAll(generatedDir, 0o755))
				oldCopy := "default-docker:\n  lookaside-staging: file:///old-staging\n"
				require.NoError(t, os.WriteFile(filepath.Join(generatedDir, "default.yaml"), []byte(oldCopy), 0o400))
				return userDir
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
			// a fixed modification time shows whether the user's file is written, even with the same content
			userFile := filepath.Join(userDir, "default.yaml")
			modTime := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, os.Chtimes(userFile, modTime, modTime))

			// twice: the second run reuses the working-dir of the first one
			for range 2 {
				err := PrepareRegistrydCustomDir(workingDir, registriesDirPath, map[string]struct{}{"localhost:55000": {}, "default": {}})
				require.NoError(t, err)
			}

			userFiles, err := os.ReadDir(userDir)
			require.NoError(t, err)
			require.Len(t, userFiles, 1, "files in the user's registries.d")
			content, err := os.ReadFile(userFile)
			require.NoError(t, err)
			assert.Equal(t, defaultDocker, string(content), "user's default.yaml")
			userInfo, err := os.Stat(userFile)
			require.NoError(t, err)
			assert.True(t, userInfo.ModTime().Equal(modTime), "user's default.yaml is not written")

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

// lookasideStaging returns the lookaside-staging location that containers/image uses with the
// registries.d at registriesDirPath, for an image of a registry without its own configuration.
// It fails when containers/image rejects the configuration, e.g. a default-docker defined twice.
func lookasideStaging(t *testing.T, registriesDirPath string) string {
	t.Helper()
	ref, err := docker.ParseReference("//registry.example.org/ns/image:latest")
	require.NoError(t, err)
	url, err := docker.SignatureStorageBaseURL(&types.SystemContext{RegistriesDirPath: registriesDirPath}, ref, true)
	require.NoError(t, err)
	return url.String()
}

// regularFiles returns the contents of the regular files under root, by path.
func regularFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			paths = append(paths, path)
		}
		return err
	})
	require.NoError(t, err)

	files := map[string]string{}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		files[path] = string(content)
	}
	return files
}

// OCPBUGS-156893: the working-dir copy must have the content that containers/image reads from the
// user's registries.d, also through symlinks, so that the generated configuration keeps the user's
// default-docker settings.
func TestPrepareRegistrydCustomDirCopiesLinkedFiles(t *testing.T) {
	const (
		staging       = "file:///user-staging"
		defaultDocker = "default-docker:\n  lookaside-staging: " + staging + "\n"
		example       = "docker:\n  registry.example.com:\n    lookaside: https://registry.example.com/sigstore\n"
	)
	files := map[string]string{"default.yaml": defaultDocker, "registry.example.com.yaml": example}

	writeFiles := func(t *testing.T, dir string) string {
		t.Helper()
		require.NoError(t, os.MkdirAll(dir, 0o755))
		for name, content := range files {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
		}
		return dir
	}
	// linkFiles creates root/registries.d with a symlink to targetDir/<name> for each file
	linkFiles := func(t *testing.T, root, targetDir string) string {
		t.Helper()
		dir := filepath.Join(root, "registries.d")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		for name := range files {
			require.NoError(t, os.Symlink(filepath.Join(targetDir, name), filepath.Join(dir, name)))
		}
		return dir
	}

	testCases := []struct {
		name string
		// setup creates the user's files under root and returns the registries.d path given to oc-mirror
		setup func(t *testing.T, root string) string
	}{
		{
			name: "regular files",
			setup: func(t *testing.T, root string) string {
				return writeFiles(t, filepath.Join(root, "registries.d"))
			},
		},
		{
			name: "relative links out of the registries.d directory",
			setup: func(t *testing.T, root string) string {
				writeFiles(t, filepath.Join(root, "shared"))
				return linkFiles(t, root, filepath.Join("..", "shared"))
			},
		},
		{
			name: "relative links out of a symlinked registries.d directory",
			setup: func(t *testing.T, root string) string {
				writeFiles(t, filepath.Join(root, "shared"))
				link := filepath.Join(t.TempDir(), "registries.d")
				require.NoError(t, os.Symlink(linkFiles(t, root, filepath.Join("..", "shared")), link))
				return link
			},
		},
		{
			name: "relative links out of a registries.d directory behind a relative symlink",
			setup: func(t *testing.T, root string) string {
				writeFiles(t, filepath.Join(root, "shared"))
				linkFiles(t, root, filepath.Join("..", "shared"))
				link := filepath.Join(root, "registries.d-link")
				require.NoError(t, os.Symlink("registries.d", link))
				return link
			},
		},
		{
			name: "absolute links",
			setup: func(t *testing.T, root string) string {
				return linkFiles(t, root, writeFiles(t, filepath.Join(root, "shared")))
			},
		},
		{
			name: "ConfigMap-style links",
			setup: func(t *testing.T, root string) string {
				dir := filepath.Join(root, "registries.d")
				writeFiles(t, filepath.Join(dir, "..2026_12_14_00_00_00.000000001"))
				require.NoError(t, os.Symlink("..2026_12_14_00_00_00.000000001", filepath.Join(dir, "..data")))
				for name := range files {
					require.NoError(t, os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)))
				}
				return dir
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			registriesDirPath := tc.setup(t, root)
			userFiles := regularFiles(t, root)
			require.Equal(t, staging+"/ns/image", lookasideStaging(t, registriesDirPath), "containers/image reads the user's settings")
			workingDir := t.TempDir()

			// twice: the second run reuses the working-dir of the first one
			for range 2 {
				err := PrepareRegistrydCustomDir(workingDir, registriesDirPath, map[string]struct{}{"localhost:55000": {}, "default": {}})
				require.NoError(t, err)
			}

			generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
			assert.Equal(t, staging+"/ns/image", lookasideStaging(t, generatedDir), "containers/image reads the user's settings from the copy")
			content, err := os.ReadFile(filepath.Join(generatedDir, "registry.example.com.yaml"))
			require.NoError(t, err)
			assert.Equal(t, example, string(content), "copied registry.example.com.yaml")
			cfg, err := parser.ParseYamlFile[registryConfiguration](filepath.Join(generatedDir, "default.yaml"))
			require.NoError(t, err)
			assert.Equal(t, &registryNamespace{LookasideStaging: staging, UseSigstoreAttachments: boolPtr(true)}, cfg.DefaultDocker)

			entries, err := os.ReadDir(generatedDir)
			require.NoError(t, err)
			for _, entry := range entries {
				assert.True(t, entry.Type().IsRegular(), "generated %s is a regular file", entry.Name())
			}
			assert.Equal(t, userFiles, regularFiles(t, root), "user's files")
		})
	}
}

// OCPBUGS-156893: a dangling symlink, which containers/image skips, in the user's registries.d or
// left in the working-dir by a previous run, must not hide or duplicate the user's default-docker.
func TestPrepareRegistrydCustomDirSkipsDanglingLinks(t *testing.T) {
	const staging = "file:///user-staging"
	sourceDir := filepath.Join(t.TempDir(), "registries.d")
	require.NoError(t, os.MkdirAll(sourceDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "custom.yaml"), []byte("default-docker:\n  lookaside-staging: "+staging+"\n"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join("..", "missing.yaml"), filepath.Join(sourceDir, "stale.yaml")))
	require.Equal(t, staging+"/ns/image", lookasideStaging(t, sourceDir), "containers/image skips the dangling link")

	// symlinks left in the working-dir copy by an earlier version
	workingDir := t.TempDir()
	generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
	require.NoError(t, os.MkdirAll(generatedDir, 0o755))
	require.NoError(t, os.Symlink(filepath.Join("..", "missing.yaml"), filepath.Join(generatedDir, "leftover.yaml")))
	leftoverTarget := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(leftoverTarget, "default.yaml"), []byte("docker: {}\n"), 0o600))
	require.NoError(t, os.Symlink(leftoverTarget, filepath.Join(generatedDir, "..data")))
	// a regular file already in the copy, e.g. restored from the mirror archive, is kept
	restored := "docker:\n  registry.example.com:\n    lookaside: https://registry.example.com/sigstore\n"
	require.NoError(t, os.WriteFile(filepath.Join(generatedDir, "restored.yaml"), []byte(restored), 0o600))

	err := PrepareRegistrydCustomDir(workingDir, sourceDir, map[string]struct{}{"localhost:55000": {}, "default": {}})
	require.NoError(t, err)

	assert.Equal(t, staging+"/ns/image", lookasideStaging(t, generatedDir), "containers/image reads a single default-docker with the user's settings")
	cfg, err := parser.ParseYamlFile[registryConfiguration](filepath.Join(generatedDir, "custom.yaml"))
	require.NoError(t, err)
	assert.Equal(t, &registryNamespace{LookasideStaging: staging, UseSigstoreAttachments: boolPtr(true)}, cfg.DefaultDocker)
	assert.NoFileExists(t, filepath.Join(generatedDir, "default.yaml"))
	_, err = os.Lstat(filepath.Join(generatedDir, "stale.yaml"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "the dangling link is not copied")

	// the leftover symlinks, which would break the archive of the working-dir, are removed, not their targets
	entries, err := os.ReadDir(generatedDir)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.True(t, entry.Type().IsRegular(), "generated %s is a regular file", entry.Name())
	}
	assert.FileExists(t, filepath.Join(leftoverTarget, "default.yaml"))
	content, err := os.ReadFile(filepath.Join(generatedDir, "restored.yaml"))
	require.NoError(t, err)
	assert.Equal(t, restored, string(content), "regular file already in the copy")
}

// OCPBUGS-156893: when a symlink in the user's registries.d no longer resolves, containers/image skips it,
// so the copy made while it resolved, by a previous run in the same working-dir, must not be kept.
func TestPrepareRegistrydCustomDirLinkStopsResolving(t *testing.T) {
	testCases := []struct {
		name string
		// update changes the user's registries.d, dir, before the second run
		update            func(t *testing.T, dir string)
		wantFile          string // the only generated file that defines default-docker
		wantDefaultDocker registryNamespace
	}{
		{
			name: "default-docker moved to another file",
			update: func(t *testing.T, dir string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(dir, "custom.yaml"), []byte("default-docker:\n  lookaside-staging: file:///new-staging\n"), 0o600))
			},
			wantFile:          "custom.yaml",
			wantDefaultDocker: registryNamespace{LookasideStaging: "file:///new-staging", UseSigstoreAttachments: boolPtr(true)},
		},
		{
			name:              "default-docker removed",
			update:            func(*testing.T, string) {},
			wantFile:          "default.yaml",
			wantDefaultDocker: registryNamespace{UseSigstoreAttachments: boolPtr(true)},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			sharedFile := filepath.Join(root, "shared.yaml")
			require.NoError(t, os.WriteFile(sharedFile, []byte("default-docker:\n  lookaside-staging: file:///old-staging\n"), 0o600))
			sourceDir := filepath.Join(root, "registries.d")
			require.NoError(t, os.MkdirAll(sourceDir, 0o755))
			require.NoError(t, os.Symlink(filepath.Join("..", "shared.yaml"), filepath.Join(sourceDir, "default.yaml")))
			workingDir := t.TempDir()

			err := PrepareRegistrydCustomDir(workingDir, sourceDir, map[string]struct{}{"localhost:55000": {}, "default": {}})
			require.NoError(t, err)
			require.NoError(t, os.Remove(sharedFile))
			tc.update(t, sourceDir)
			err = PrepareRegistrydCustomDir(workingDir, sourceDir, map[string]struct{}{"localhost:55000": {}, "default": {}})
			require.NoError(t, err)

			generatedDir := GetWorkingDirRegistrydConfigPath(workingDir)
			lookasideStaging(t, generatedDir) // containers/image accepts the configuration: a single default-docker
			entries, err := os.ReadDir(generatedDir)
			require.NoError(t, err)
			var defaultDockerFiles []string
			for _, entry := range entries {
				if filepath.Ext(entry.Name()) != ".yaml" {
					continue
				}
				cfg, err := parser.ParseYamlFile[registryConfiguration](filepath.Join(generatedDir, entry.Name()))
				require.NoError(t, err)
				if cfg.DefaultDocker != nil {
					defaultDockerFiles = append(defaultDockerFiles, entry.Name())
					assert.Equal(t, tc.wantDefaultDocker, *cfg.DefaultDocker, "default-docker in %s", entry.Name())
				}
			}
			assert.Equal(t, []string{tc.wantFile}, defaultDockerFiles, "files defining default-docker")
		})
	}
}

// A registries.d file that cannot be read, which containers/image rejects too, is reported.
func TestPrepareRegistrydCustomDirUnreadableFile(t *testing.T) {
	sourceDir := filepath.Join(t.TempDir(), "registries.d")
	require.NoError(t, os.MkdirAll(sourceDir, 0o755))
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(sourceDir, "directory.yaml")))
	ref, err := docker.ParseReference("//registry.example.org/ns/image:latest")
	require.NoError(t, err)
	_, err = docker.SignatureStorageBaseURL(&types.SystemContext{RegistriesDirPath: sourceDir}, ref, true)
	require.Error(t, err, "containers/image rejects the registries.d")

	err = PrepareRegistrydCustomDir(t.TempDir(), sourceDir, map[string]struct{}{"localhost:55000": {}, "default": {}})
	assert.ErrorContains(t, err, "directory.yaml")
}
