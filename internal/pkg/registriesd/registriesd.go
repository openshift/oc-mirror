package registriesd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/otiai10/copy"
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

func copyDefaultConfigsToWorkingDir(defaultRegistrydConfigPath, customRegistrydConfigPath string) error {
	if err := os.MkdirAll(filepath.Dir(customRegistrydConfigPath), 0755); err != nil {
		return fmt.Errorf("error creating folder %s %w", filepath.Dir(customRegistrydConfigPath), err)
	}

	// A previous run may have left the copy as a symlink to the user's registries.d directory.
	// Remove the link, not its target, so that the copy below is not made into that directory.
	if info, err := os.Lstat(customRegistrydConfigPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(customRegistrydConfigPath); err != nil {
			return fmt.Errorf("error removing symlink %s %w", customRegistrydConfigPath, err)
		}
	}

	// Copy the contents of a symlinked registries.d directory, not the symlink itself.
	sourceRegistrydConfigPath, err := filepath.EvalSymlinks(defaultRegistrydConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("error resolving %s %w", defaultRegistrydConfigPath, err)
	}

	if err := copy.Copy(sourceRegistrydConfigPath, customRegistrydConfigPath); err != nil {
		return fmt.Errorf("error copying from dir %s to %s %w", defaultRegistrydConfigPath, filepath.Dir(customRegistrydConfigPath), err)
	}

	return nil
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

// writeRegistryConfigFile writes a temporary file and renames it to registryFileAbsPath, so that a
// symlink copied from the user's registries.d is replaced instead of followed, and a read-only copy
// does not need to be writable.
func writeRegistryConfigFile(registryFileAbsPath string, registryConfigStruct registryConfiguration) error {
	registryDir := filepath.Dir(registryFileAbsPath)
	err := os.MkdirAll(registryDir, 0755)
	if err != nil {
		return fmt.Errorf("error creating cache")
	}

	ccBytes, err := yaml.Marshal(registryConfigStruct)
	if err != nil {
		return fmt.Errorf("error marshaling registry config struct %w", err)
	}

	// not a registryConfigExtension file, so that containers/image never reads it
	tmpFile, err := os.CreateTemp(registryDir, "."+filepath.Base(registryFileAbsPath)+".*.tmp")
	if err != nil {
		return fmt.Errorf("error creating registry config file %w", err)
	}
	defer os.Remove(tmpFile.Name()) // no-op once renamed

	if _, err := tmpFile.Write(ccBytes); err != nil {
		tmpFile.Close()
		return fmt.Errorf("error wring the registry config file %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("error writing the registry config file %w", err)
	}
	if err := os.Rename(tmpFile.Name(), registryFileAbsPath); err != nil {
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
		if file.IsDir() || filepath.Ext(file.Name()) != registryConfigExtension {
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
