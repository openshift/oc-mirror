package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func helmHookImages(tags ...string) map[string]string {
	images := make(map[string]string, len(tags))
	for _, tag := range tags {
		images[testCatalogRepo+":"+tag] = bundleImage(tag)
	}
	return images
}

var _ = Describe("helm", func() {
	var workDir string

	BeforeEach(func() {
		workDir = setupWorkDir()
	})

	AfterEach(func() {
		cleanupWorkDir(workDir)
	})

	Describe("skipHooks", func() {
		const (
			mainAppTag       = "foo-bundle-v0.1.0"
			lifecycleHookTag = "foo-bundle-v0.2.0"
			mixedHookTag     = "foo-bundle-v0.3.0"
			testHookTag      = "foo-bundle-v0.3.1"
			legacyTestTag    = "foo-bundle-v0.3.2"
		)

		var chartPath string

		BeforeEach(func() {
			chartPath = filepath.Join(workDir, "hooks-chart")
			srcChartDir := filepath.Join(testdataDir, "helm-charts", "hooks")
			Expect(originRegistry.RenderDir(srcChartDir, chartPath)).To(Succeed(), "failed to render hooks helm chart")
		})

		writeHelmConfig := func(kind, section, helmSkipHooks, chartSkipHooks string) string {
			var b strings.Builder
			fmt.Fprintf(&b, "kind: %s\napiVersion: mirror.openshift.io/v2alpha1\n%s:\n  helm:\n", kind, section)
			if helmSkipHooks != "" {
				fmt.Fprintf(&b, "    skipHooks: %s\n", helmSkipHooks)
			}
			fmt.Fprintf(&b, "    local:\n    - name: hooks\n      path: %s\n", chartPath)
			if chartSkipHooks != "" {
				fmt.Fprintf(&b, "      skipHooks: %s\n", chartSkipHooks)
			}
			path := filepath.Join(workDir, strings.ToLower(kind)+".yaml")
			Expect(os.WriteFile(path, []byte(b.String()), 0o600)).To(Succeed())
			return path
		}

		It("should mirror and delete helm hook images according to skipHooks across mirrorToDisk, diskToMirror, and delete", func() {
			// Chart-level skipHooks=none overrides helm-level skipHooks=all, so all hook images
			// (including test and test-success) are archived and pushed.
			isc := writeHelmConfig("ImageSetConfiguration", "mirror", "all", "none")
			// Delete omits skipHooks, exercising the default ("test"): main, lifecycle, and mixed
			// hook images are deleted while test-only hook images remain in the registry.
			disc := writeHelmConfig("DeleteImageSetConfiguration", "delete", "", "")

			allImages := helmHookImages(mainAppTag, lifecycleHookTag, mixedHookTag, testHookTag, legacyTestTag)

			By("running mirrorToDisk with helm.skipHooks=all and chart.skipHooks=none")
			result, err := runner.MirrorToDisk(ctx, isc, workDir, "--remove-signatures=true")
			expectOcMirrorCommandSuccess(result, err)

			By("verifying the tar archive contains main, lifecycle, mixed, and test hook images")
			expectArchiveContainsExactly(workDir, allImages)

			By("running diskToMirror")
			result, err = runner.DiskToMirror(ctx, isc, workDir, testRegistry.Endpoint(),
				"--remove-signatures=true", "--dest-tls-verify=false")
			expectOcMirrorCommandSuccess(result, err)

			By("verifying all images were mirrored to the destination registry")
			expectRegistryContainsExactly(*testRegistry, allImages)

			By("running delete phase 1 with default skipHooks (test)")
			result, err = runner.DeletePhaseOne(ctx, disc, workDir, "", testRegistry.Endpoint(), "--dest-tls-verify=false")
			expectOcMirrorCommandSuccess(result, err)
			expectValidDeleteImagesFiles(workDir, "")

			By("running delete phase 2")
			deleteYaml := filepath.Join(workDir, "working-dir", "delete", "delete-images.yaml")
			result, err = runner.DeletePhaseTwo(ctx, deleteYaml, testRegistry.Endpoint(), "--dest-tls-verify=false")
			expectOcMirrorCommandSuccess(result, err)

			By("verifying main, lifecycle, and mixed hook images were deleted while test hook images remain")
			expectRegistryContainsExactly(*testRegistry, helmHookImages(testHookTag, legacyTestTag))
		})
	})
})
