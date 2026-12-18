package registriesd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.podman.io/storage/pkg/fileutils"
	"sigs.k8s.io/yaml"

	"github.com/openshift/oc-mirror/v2/internal/pkg/parser"
)

const (
	systemRegistriesDirPath string = "/etc/containers/registries.d"
	containersSubPath       string = "containers"
	registriesDSubPath      string = "registries.d"
	// defaultRegistry is the key, in the registry hosts given to PrepareRegistrydCustomDir,
	// that stands for the default-docker configuration used by registries without their own.
	defaultRegistry string = "default"
	// registryConfigExtension is the extension of the registries.d files that containers/image reads.
	registryConfigExtension string = ".yaml"
)

// registryConfigFile is a registries.d configuration file and its parsed contents.
type registryConfigFile struct {
	path   string
	config registryConfiguration
}

var userRegistriesDir = filepath.FromSlash(".config/containers/registries.d")

func PrepareRegistrydCustomDir(workingDir, registriesDirPath string, registryHosts map[string]struct{}) error {
	var defaultRegistrydConfigPath, customRegistrydConfigPath string
	var err error

	if registriesDirPath != "" {
		defaultRegistrydConfigPath = registriesDirPath
	} else {
		if defaultRegistrydConfigPath, err = GetDefaultRegistrydConfigPath(); err != nil {
			return fmt.Errorf("error getting the default registryd config path : %w", err)
		}
	}

	customRegistrydConfigPath = GetWorkingDirRegistrydConfigPath(workingDir)

	if err := copyDefaultConfigsToWorkingDir(defaultRegistrydConfigPath, customRegistrydConfigPath); err != nil {
		return fmt.Errorf("error copying default registryd configs to custom registryd config path : %w", err)
	}

	if err := addRegistriesd(customRegistrydConfigPath, registryHosts); err != nil {
		return err
	}

	return nil
}

func GetDefaultRegistrydConfigPath() (string, error) {
	// Use os.UserHomeDir() instead of user.Current() to support containerized
	// environments with arbitrary UIDs that don't exist in /etc/passwd.
	// os.UserHomeDir() reads $HOME env var first, avoiding passwd lookups.
	homeDir, err := os.UserHomeDir()
	if err == nil {
		return registriesDirPathWithHomeDir(homeDir), nil
	}

	// Fall back to system default if home directory cannot be determined.
	return systemRegistriesDirPath, nil
}

func registriesDirPathWithHomeDir(homeDir string) string {
	userRegistriesDirPath := filepath.Join(homeDir, userRegistriesDir)
	if err := fileutils.Exists(userRegistriesDirPath); err == nil {
		return userRegistriesDirPath
	}
	return systemRegistriesDirPath
}

func GetWorkingDirRegistrydConfigPath(workingDir string) string {
	return filepath.Join(workingDir, containersSubPath, registriesDSubPath)
}

// copyDefaultConfigsToWorkingDir copies to customRegistrydConfigPath the content that containers/image
// reads from the registries.d files in defaultRegistrydConfigPath. Like containers/image, it follows
// symlinks, including relative ones that point out of the directory, and skips the files that do not
// resolve. The copies are regular files, so that they keep that content in the working-dir, and
// writing them never reaches the user's files through a symlink left by a previous run.
func copyDefaultConfigsToWorkingDir(defaultRegistrydConfigPath, customRegistrydConfigPath string) error {
	// A previous run may have left the copy as a symlink to the user's registries.d directory.
	// Remove the link, not its target, so that the copy below is not made into that directory.
	if err := removeSymlink(customRegistrydConfigPath); err != nil {
		return err
	}

	if err := os.MkdirAll(customRegistrydConfigPath, 0755); err != nil {
		return fmt.Errorf("error creating folder %s %w", customRegistrydConfigPath, err)
	}

	// This copy never creates symlinks: the ones left by an earlier version would keep pointing to
	// the user's files, and make the archive of the working-dir fail.
	if err := removeSymlinks(customRegistrydConfigPath); err != nil {
		return err
	}

	files, err := os.ReadDir(defaultRegistrydConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("error reading dir %s %w", defaultRegistrydConfigPath, err)
	}

	for _, file := range files {
		if !isRegistryConfigEntry(file) {
			continue
		}
		sourcePath := filepath.Join(defaultRegistrydConfigPath, file.Name())
		if err := copyRegistryConfigFile(sourcePath, filepath.Join(customRegistrydConfigPath, file.Name())); err != nil {
			return err
		}
	}

	return nil
}

// isRegistryConfigEntry reports whether containers/image reads the registries.d entry: a file, or a
// symlink, with the registryConfigExtension.
func isRegistryConfigEntry(entry os.DirEntry) bool {
	return !entry.IsDir() && filepath.Ext(entry.Name()) == registryConfigExtension
}

// removeSymlink removes path, but not its target, when it is a symlink.
func removeSymlink(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("error removing symlink %s %w", path, err)
		}
	}
	return nil
}

// removeSymlinks removes the symlinks in dir, but not their targets.
func removeSymlinks(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("error reading dir %s %w", dir, err)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("error removing symlink %s %w", filepath.Join(dir, entry.Name()), err)
		}
	}
	return nil
}

// copyRegistryConfigFile writes the content of sourcePath, following symlinks, to a regular file at
// targetPath. A dangling symlink, which containers/image skips too, is not copied, and the copy that a
// previous run made while it resolved is removed.
func copyRegistryConfigFile(sourcePath, targetPath string) error {
	content, err := os.ReadFile(sourcePath)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("error removing %s %w", targetPath, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("error reading registry config file %w", err)
	}
	return writeFileAtomically(targetPath, content)
}

func addRegistriesd(customizableRegistriesDir string, registries map[string]struct{}) error {

	configs, err := loadRegistryConfigFiles(customizableRegistriesDir)
	if err != nil && errors.Is(err, configUnmarshalError{}) {
		return err
	}

	if _, ok := registries[defaultRegistry]; ok {
		delete(registries, defaultRegistry)
		if err := enableDefaultDockerSigstoreAttachments(customizableRegistriesDir, configs); err != nil {
			return err
		}
	}

	mandatoryRegistriesWithoutConfig(configs, registries)

	for reg := range registries {
		if err := addRegistryd(customizableRegistriesDir, reg); err != nil {
			return err
		}
	}
	return nil
}

// enableDefaultDockerSigstoreAttachments makes the default-docker configuration use sigstore
// attachments, which registries without their own configuration (e.g. the source registries)
// rely on to have their sigstore signatures copied, unless use-sigstore-attachments is already
// set explicitly. The other default-docker settings, e.g. a lookaside-staging location, are kept.
//
// containers/image rejects a default-docker defined in more than one file, so the file that
// already defines it is updated. When no file defines it, default.yaml is used.
func enableDefaultDockerSigstoreAttachments(customizableRegistriesDir string, configFiles []registryConfigFile) error {
	target := registryConfigFile{path: filepath.Join(customizableRegistriesDir, fileName(defaultRegistry))}
	if i := slices.IndexFunc(configFiles, func(f registryConfigFile) bool { return f.config.DefaultDocker != nil }); i >= 0 {
		target = configFiles[i]
	} else if i := slices.IndexFunc(configFiles, func(f registryConfigFile) bool { return f.path == target.path }); i >= 0 {
		target = configFiles[i]
	}

	var defaultDocker registryNamespace
	if target.config.DefaultDocker != nil {
		defaultDocker = *target.config.DefaultDocker
	}
	if defaultDocker.UseSigstoreAttachments != nil {
		return nil
	}
	defaultDocker.UseSigstoreAttachments = boolPtr(true)
	target.config.DefaultDocker = &defaultDocker

	return writeRegistryConfigFile(target.path, target.config)
}

func addRegistryd(customizableRegistriesDir, registryHost string) error {
	registryFileName := fileName(registryHost)
	registryFileAbsPath := filepath.Join(customizableRegistriesDir, registryFileName)

	return writeRegistryConfigFile(registryFileAbsPath, registryConfiguration{
		Docker: map[string]registryNamespace{
			registryHost: {
				UseSigstoreAttachments: boolPtr(true),
			},
		},
	})
}

func fileName(registryURL string) string {
	return registryURL + registryConfigExtension
}

func writeRegistryConfigFile(registryFileAbsPath string, registryConfigStruct registryConfiguration) error {
	ccBytes, err := yaml.Marshal(registryConfigStruct)
	if err != nil {
		return fmt.Errorf("error marshaling registry config struct %w", err)
	}

	return writeFileAtomically(registryFileAbsPath, ccBytes)
}

// writeFileAtomically writes a temporary file and renames it to path, so that a symlink left in the
// working-dir is replaced instead of followed, and a read-only file does not need to be writable.
func writeFileAtomically(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("error creating folder %s %w", dir, err)
	}

	// not a registryConfigExtension file, so that containers/image never reads it
	tmpFile, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("error creating registry config file %w", err)
	}
	defer os.Remove(tmpFile.Name()) // no-op once renamed

	if _, err := tmpFile.Write(content); err != nil {
		tmpFile.Close()
		return fmt.Errorf("error wring the registry config file %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("error writing the registry config file %w", err)
	}
	if err := os.Rename(tmpFile.Name(), path); err != nil {
		return fmt.Errorf("error writing the registry config file %w", err)
	}

	return nil
}

// loadRegistryConfigFiles parses the registries.d files that containers/image reads.
func loadRegistryConfigFiles(customizableRegistriesDir string) ([]registryConfigFile, error) {
	configFiles := []registryConfigFile{}

	files, err := os.ReadDir(customizableRegistriesDir)
	if err != nil {
		return nil, fmt.Errorf("error reading custom registriesd directory %w", err)
	}

	for _, file := range files {
		if !isRegistryConfigEntry(file) {
			continue
		}

		filePath := filepath.Join(customizableRegistriesDir, file.Name())

		var registryConfigStruct registryConfiguration
		if registryConfigStruct, err = parser.ParseYamlFile[registryConfiguration](filePath); err != nil {
			return nil, configUnmarshalError{err: err}
		}
		configFiles = append(configFiles, registryConfigFile{path: filePath, config: registryConfigStruct})
	}

	return configFiles, nil
}

func mandatoryRegistriesWithoutConfig(configFiles []registryConfigFile, registries map[string]struct{}) {
	zeroStruct := registryNamespace{}
	for _, configFile := range configFiles {
		for dockerReg, dockerRegValue := range configFile.config.Docker {
			for registry := range registries {
				if strings.Contains(dockerReg, registry) && dockerRegValue != zeroStruct {
					delete(registries, registry)
				}
			}
		}
	}
}
