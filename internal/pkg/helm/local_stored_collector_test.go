package helm

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otiai10/copy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	helmchart "helm.sh/helm/v3/pkg/chart"
	helmrelease "helm.sh/helm/v3/pkg/release"
	helmrepo "helm.sh/helm/v3/pkg/repo"

	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
	"github.com/openshift/oc-mirror/v2/internal/pkg/consts"
	"github.com/openshift/oc-mirror/v2/internal/pkg/folder"
	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/openshift/oc-mirror/v2/internal/pkg/mirror"
)

var (
	testChartsDataPath  = filepath.Join(consts.TestFolder, "helm-data", "charts")
	testIndexesDataPath = filepath.Join(consts.TestFolder, "helm-data", "indexes")
)

const (
	testLocalStorageFQDN = "localhost:8888"
	testDest             = consts.DockerProtocol + "myreg:5000/test"
)

var (
	tempChartDir   string
	tempIndexesDir string

	cfg = v2alpha1.ImageSetConfiguration{
		ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
			Mirror: v2alpha1.Mirror{},
		},
	}
)

type MockIndexDownloader struct{}

type MockChartDownloader struct{}

type MockHttpClient struct{}

type testCase struct {
	caseName           string
	mirrorMode         string
	helmConfig         v2alpha1.Helm
	localStorage       string
	dest               string
	generateV1DestTags bool
	expectedResult     []v2alpha1.CopyImageSchema
	expectedError      error
}

func TestHelmImageCollector(t *testing.T) {
	log := clog.New("trace")

	testCases := []testCase{
		{
			caseName:     "local helm chart - MirrorToDisk: should pass",
			mirrorMode:   mirror.MirrorToDisk,
			localStorage: testLocalStorageFQDN,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "podinfo-local", Path: filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Destination: consts.DockerProtocol + "localhost:8888/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "local helm chart - MirrorToDisk images by tag and digest: should pass",
			mirrorMode:   mirror.MirrorToDisk,
			localStorage: testLocalStorageFQDN,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "ingress-nginx", Path: filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller@sha256:d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Destination: consts.DockerProtocol + "localhost:8888/ingress-nginx/controller:sha256-d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Origin:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller:v1.12.1@sha256:d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/kube-webhook-certgen@sha256:e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Destination: consts.DockerProtocol + "localhost:8888/ingress-nginx/kube-webhook-certgen:sha256-e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Origin:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/kube-webhook-certgen:v1.5.2@sha256:e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "repositories helm chart - charts included - MirrorToDisk: should pass",
			mirrorMode:   mirror.MirrorToDisk,
			localStorage: testLocalStorageFQDN,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "podinfo", URL: "https://stefanprodan.github.io/podinfo", Charts: []v2alpha1.Chart{{Name: "podinfo", Version: "5.0.0"}}},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Destination: consts.DockerProtocol + "localhost:8888/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "repositories helm chart - charts not included - MirrorToDisk: should pass",
			mirrorMode:   mirror.MirrorToDisk,
			localStorage: testLocalStorageFQDN,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "sbo", URL: "https://redhat-developer.github.io/service-binding-operator-helm-chart/"},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Destination: consts.DockerProtocol + "localhost:8888/redhat-developer/servicebinding-operator:sha256-69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Destination: "docker://localhost:8888/redhat-developer/servicebinding-operator:sha256-cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Destination: "docker://localhost:8888/redhat-developer/servicebinding-operator:sha256-de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:   "local helm chart - MirrorToMirror: should pass",
			mirrorMode: mirror.MirrorToMirror,
			dest:       testDest,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "podinfo-local", Path: filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://ghcr.io/stefanprodan/podinfo:5.0.0",
					Destination: testDest + "/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:   "local helm chart - MirrorToMirror images by tag and digest: should pass",
			mirrorMode: mirror.MirrorToMirror,
			dest:       testDest,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "ingress-nginx", Path: filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://registry.k8s.io/ingress-nginx/controller@sha256:d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Destination: testDest + "/ingress-nginx/controller:v1.12.1",
					Origin:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller:v1.12.1@sha256:d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/kube-webhook-certgen@sha256:e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Destination: testDest + "/ingress-nginx/kube-webhook-certgen:v1.5.2",
					Origin:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/kube-webhook-certgen:v1.5.2@sha256:e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:   "repositories helm chart - charts included - MirrorToMirror: should pass",
			mirrorMode: mirror.MirrorToMirror,
			dest:       testDest,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "podinfo", URL: "https://stefanprodan.github.io/podinfo", Charts: []v2alpha1.Chart{{Name: "podinfo", Version: "5.0.0"}}},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://ghcr.io/stefanprodan/podinfo:5.0.0",
					Destination: testDest + "/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:   "repositories helm chart - charts not included - MirrorToMirror: should pass",
			mirrorMode: mirror.MirrorToMirror,
			dest:       testDest,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "sbo", URL: "https://redhat-developer.github.io/service-binding-operator-helm-chart/"},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/redhat-developer/servicebinding-operator@sha256:de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "local helm chart - diskToMirror: should pass",
			mirrorMode:   mirror.DiskToMirror,
			localStorage: testLocalStorageFQDN,
			dest:         testDest,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "podinfo-local", Path: filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/stefanprodan/podinfo:5.0.0",
					Destination: testDest + "/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "local helm chart - DiskToMirror images by tag and digest: should pass",
			mirrorMode:   mirror.DiskToMirror,
			localStorage: testLocalStorageFQDN,
			dest:         testDest,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "ingress-nginx", Path: filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Destination: testDest + "/ingress-nginx/controller:v1.12.1",
					Origin:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller:v1.12.1@sha256:d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/kube-webhook-certgen:sha256-e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Destination: testDest + "/ingress-nginx/kube-webhook-certgen:v1.5.2",
					Origin:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/kube-webhook-certgen:v1.5.2@sha256:e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "repositories helm chart - charts included - diskToMirror: should pass",
			mirrorMode:   mirror.DiskToMirror,
			localStorage: testLocalStorageFQDN,
			dest:         testDest,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "podinfo", URL: "https://stefanprodan.github.io/podinfo", Charts: []v2alpha1.Chart{{Name: "podinfo", Version: "5.0.0"}}},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/stefanprodan/podinfo:5.0.0",
					Destination: testDest + "/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "repositories helm chart - charts not included - diskToMirror: should pass",
			mirrorMode:   mirror.DiskToMirror,
			localStorage: testLocalStorageFQDN,
			dest:         testDest,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "sbo", URL: "https://redhat-developer.github.io/service-binding-operator-helm-chart/"},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Destination: testDest + "/redhat-developer/servicebinding-operator:sha256-de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "repositories helm chart - charts not included - diskToMirror with generateV1Tags: should pass",
			mirrorMode:   mirror.DiskToMirror,
			localStorage: testLocalStorageFQDN,
			dest:         testDest,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{Name: "sbo", URL: "https://redhat-developer.github.io/service-binding-operator-helm-chart/"},
				},
			},
			generateV1DestTags: true,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:16286ac84ddd521897d92472dae857a4c18479f255b725dfb683bc72df6e0865",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:ac47f496fb7ecdcbc371f8c809fad2687ec0c35bbc8c522a7ab63b3e5ffd90ea",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e4259939a496f292a31b5e57760196d63a8182b999164d93a446da48c4ea24eb",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:30bf7f0f21024bb2e1e4db901b1f5e89ab56e0f3197a919d2bbb670f3fe5223a",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:67c2a2502f59fac1e7ded9ed19b59bbd4e50f5559a13978a87ecd2283b81e067",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:e01016cacae84dfb6eaf7a1022130e7d95e2a8489c38d4d46e4f734848e93849",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:f79f6999a15534dbe56e658caf94fc4b7afb5ceeb7b49f32a60ead06fbd7c3fc",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:69a95c6216ead931e01e4144ae8f4fb7ab35d1f68a14c18f6860a085ccb950f5",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:cc5aab01ddd3744510c480eb4f58b834936a833d36bec5c9c13fb40bbb06c663",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/redhat-developer/servicebinding-operator:sha256-de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Destination: testDest + "/redhat-developer/servicebinding-operator:latest",
					Origin:      consts.DockerProtocol + "quay.io/redhat-developer/servicebinding-operator@sha256:de1881753e82c51b31e958fcf383cb35b0f70f6ec99d402d42243e595d00c6dd",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "local helm chart with images on deployment env vars- MirrorToDisk: should pass",
			mirrorMode:   mirror.MirrorToDisk,
			localStorage: testLocalStorageFQDN,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "test-mirror-helm", Path: filepath.Join(testChartsDataPath, "test-mirror-helm-0.3.0.tgz"), ImagePaths: []string{"{.spec.template.spec.containers[*].env[*].value}"}},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://quay.io/nginx/nginx-ingress:latest",
					Destination: "docker://localhost:8888/nginx/nginx-ingress:latest",
					Origin:      consts.DockerProtocol + "quay.io/nginx/nginx-ingress:latest",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/prometheus/prometheus:latest",
					Destination: "docker://localhost:8888/prometheus/prometheus:latest",
					Origin:      consts.DockerProtocol + "quay.io/prometheus/prometheus:latest",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "local helm chart - aliased sub-chart - MirrorToDisk: should pass",
			mirrorMode:   mirror.MirrorToDisk,
			localStorage: testLocalStorageFQDN,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "my-chart-with-subchart-alias", Path: filepath.Join(testChartsDataPath, "my-chart-with-subchart-alias-0.1.0.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://quay.io/rhdh-community/rhdh:next",
					Destination: "docker://localhost:8888/rhdh-community/rhdh:next",
					Origin:      consts.DockerProtocol + "quay.io/rhdh-community/rhdh:next",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://nginx:1.16.0",
					Destination: "docker://localhost:8888/nginx:1.16.0",
					Origin:      consts.DockerProtocol + "nginx:1.16.0",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/fedora/postgresql-15:latest",
					Destination: "docker://localhost:8888/fedora/postgresql-15:latest",
					Origin:      consts.DockerProtocol + "quay.io/fedora/postgresql-15:latest",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:   "local helm chart - aliased sub-chart - MirrorToMirror: should pass",
			mirrorMode: mirror.MirrorToMirror,
			dest:       testDest,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "my-chart-with-subchart-alias", Path: filepath.Join(testChartsDataPath, "my-chart-with-subchart-alias-0.1.0.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      "docker://quay.io/rhdh-community/rhdh:next",
					Destination: testDest + "/rhdh-community/rhdh:next",
					Origin:      consts.DockerProtocol + "quay.io/rhdh-community/rhdh:next",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://nginx:1.16.0",
					Destination: testDest + "/nginx:1.16.0",
					Origin:      consts.DockerProtocol + "nginx:1.16.0",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      "docker://quay.io/fedora/postgresql-15:latest",
					Destination: testDest + "/fedora/postgresql-15:latest",
					Origin:      consts.DockerProtocol + "quay.io/fedora/postgresql-15:latest",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
		{
			caseName:     "local helm chart - aliased sub-chart - DiskToMirror: should pass",
			mirrorMode:   mirror.DiskToMirror,
			localStorage: testLocalStorageFQDN,
			dest:         testDest,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "my-chart-with-subchart-alias", Path: filepath.Join(testChartsDataPath, "my-chart-with-subchart-alias-0.1.0.tgz")},
				},
			},
			generateV1DestTags: false,
			expectedResult: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/rhdh-community/rhdh:next",
					Destination: testDest + "/rhdh-community/rhdh:next",
					Origin:      consts.DockerProtocol + "quay.io/rhdh-community/rhdh:next",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/nginx:1.16.0",
					Destination: testDest + "/nginx:1.16.0",
					Origin:      consts.DockerProtocol + "nginx:1.16.0",
					Type:        v2alpha1.TypeHelmImage,
				},
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/fedora/postgresql-15:latest",
					Destination: testDest + "/fedora/postgresql-15:latest",
					Origin:      consts.DockerProtocol + "quay.io/fedora/postgresql-15:latest",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
			expectedError: nil,
		},
	}

	tempDir := t.TempDir()
	workingDir, err := prepareFolder(tempDir)
	assert.NoError(t, err)

	for _, testCase := range testCases {
		t.Run(testCase.caseName, func(t *testing.T) {
			_, srcOpts := mirror.ImageSrcFlags(nil, nil, nil, "src-", "screds")
			opts := mirror.CopyOptions{
				Mode:             testCase.mirrorMode,
				Global:           &mirror.GlobalOptions{WorkingDir: workingDir},
				LocalStorageFQDN: testCase.localStorage,
				Destination:      testCase.dest,
				SrcImage:         srcOpts,
			}

			cfg.Mirror.Helm = testCase.helmConfig

			ctx := context.Background()

			mockIndexDownloader := MockIndexDownloader{}
			mockChartDownloader := MockChartDownloader{}
			mockHttpClient := MockHttpClient{}

			helmCollector := New(log, cfg, opts, mockIndexDownloader, mockChartDownloader, mockHttpClient)
			if testCase.generateV1DestTags {
				helmCollector = WithV1Tags(helmCollector)
			}
			if testCase.mirrorMode == mirror.DiskToMirror {
				prepareDiskToMirror(testCase)
			}

			imgs, err := helmCollector.HelmImageCollector(ctx)

			if testCase.expectedError == nil {
				assert.NoError(t, err)
			}

			if len(testCase.expectedResult) > 0 {
				assert.NotEmpty(t, imgs.AllImages)
				assert.ElementsMatch(t, testCase.expectedResult, imgs.AllImages)
			}
		})
	}
}

func TestCreateIndexFileNormalizesRepositoryURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "repository URL without trailing slash",
			url:  "https://example.test/charts",
			want: "https://example.test/charts/index.yaml",
		},
		{
			name: "repository URL with trailing slash",
			url:  "https://example.test/charts/",
			want: "https://example.test/charts/index.yaml",
		},
		{
			name: "repository URL already ending in index",
			url:  "https://example.test/charts/index.yaml",
			want: "https://example.test/charts/index.yaml",
		},
		{
			name: "repository URL preserves query",
			url:  "https://example.test/charts?channel=stable",
			want: "https://example.test/charts/index.yaml?channel=stable",
		},
		{
			name: "repository URL preserves escaped path",
			url:  "https://example.test/charts%2Fstable",
			want: "https://example.test/charts%2Fstable/index.yaml",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lsc = &LocalStorageCollector{
				Opts: mirror.CopyOptions{
					Global: &mirror.GlobalOptions{WorkingDir: t.TempDir()},
				},
			}
			client := &recordingHTTPClient{}
			wClient = client

			_, err := createIndexFile(tc.url)

			assert.NoError(t, err)
			assert.Equal(t, tc.want, client.requestedURL)
		})
	}
}

func TestHelmImageCollectorNormalizesRepositoryURL(t *testing.T) {
	for _, mode := range []string{mirror.MirrorToDisk, mirror.MirrorToMirror} {
		t.Run(mode, func(t *testing.T) {
			workingDir, err := prepareFolder(t.TempDir())
			assert.NoError(t, err)

			_, srcOpts := mirror.ImageSrcFlags(nil, nil, nil, "src-", "screds")
			opts := mirror.CopyOptions{
				Mode:        mode,
				Global:      &mirror.GlobalOptions{WorkingDir: workingDir},
				Destination: testDest,
				SrcImage:    srcOpts,
			}
			config := v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{
						Helm: v2alpha1.Helm{
							Repositories: []v2alpha1.Repository{{
								Name: "example",
								URL:  "https://example.test/charts",
							}},
						},
					},
				},
			}
			client := &recordingHTTPClient{}

			collector := New(clog.New("trace"), config, opts, MockIndexDownloader{}, MockChartDownloader{}, client)
			imgs, err := collector.HelmImageCollector(context.Background())

			assert.NoError(t, err)
			assert.Equal(t, "https://example.test/charts/index.yaml", client.requestedURL)
			assert.NotEmpty(t, imgs.AllImages)
		})
	}
}

func TestHelmImageCollectorNoSlashArchiveRoundTrip(t *testing.T) {
	workingDir, err := prepareFolder(t.TempDir())
	assert.NoError(t, err)

	config := v2alpha1.ImageSetConfiguration{
		ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
			Mirror: v2alpha1.Mirror{
				Helm: v2alpha1.Helm{
					Repositories: []v2alpha1.Repository{{
						Name: "example",
						URL:  "https://example.test/charts",
					}},
				},
			},
		},
	}
	_, srcOpts := mirror.ImageSrcFlags(nil, nil, nil, "src-", "screds")

	m2dOpts := mirror.CopyOptions{
		Mode:     mirror.MirrorToDisk,
		Global:   &mirror.GlobalOptions{WorkingDir: workingDir},
		SrcImage: srcOpts,
	}
	m2dClient := &recordingHTTPClient{}
	m2dCollector := New(clog.New("trace"), config, m2dOpts, MockIndexDownloader{}, MockChartDownloader{}, m2dClient)
	_, err = m2dCollector.HelmImageCollector(context.Background())
	assert.NoError(t, err)

	d2mOpts := mirror.CopyOptions{
		Mode:             mirror.DiskToMirror,
		Global:           &mirror.GlobalOptions{WorkingDir: workingDir},
		LocalStorageFQDN: testLocalStorageFQDN,
		Destination:      testDest,
		SrcImage:         srcOpts,
	}
	d2mCollector := New(clog.New("trace"), config, d2mOpts, nil, nil, nil)
	imgs, err := d2mCollector.HelmImageCollector(context.Background())

	assert.NoError(t, err)
	assert.Equal(t, "https://example.test/charts/index.yaml", m2dClient.requestedURL)
	assert.NotEmpty(t, imgs.AllImages)
}

func TestCreateIndexFileReturnsHTTPError(t *testing.T) {
	lsc = &LocalStorageCollector{
		Opts: mirror.CopyOptions{
			Global: &mirror.GlobalOptions{WorkingDir: t.TempDir()},
		},
	}
	client := &recordingHTTPClient{statusCode: http.StatusNotFound}
	wClient = client

	_, err := createIndexFile("https://example.test/charts")

	assert.Error(t, err)
	assert.ErrorContains(t, err, "status code")
	assert.Equal(t, "https://example.test/charts/index.yaml", client.requestedURL)
}

// TestResolveChartPath verifies that resolveChartPath tolerates mismatches
// between the version string in the ImageSetConfiguration and the "v" prefix
// that a Helm repository may embed in its tarball filenames.
func TestResolveChartPath(t *testing.T) {
	dir := t.TempDir()

	// chartA-1.0.0.tgz  – version stored without "v"
	// chartB-v2.0.0.tgz – version stored with "v"
	chartAFile := filepath.Join(dir, "chartA-1.0.0.tgz")
	chartBFile := filepath.Join(dir, "chartB-v2.0.0.tgz")
	assert.NoError(t, os.WriteFile(chartAFile, []byte("placeholder"), 0600))
	assert.NoError(t, os.WriteFile(chartBFile, []byte("placeholder"), 0600))

	// resolveChartPath calls lsc.Log.Debug; initialise the global so the
	// helper does not panic.
	lsc = &LocalStorageCollector{Log: clog.New("trace")}

	tests := []struct {
		name      string
		chartName string
		version   string
		wantPath  string
		wantErr   bool
	}{
		{
			name:      "exact match – no v prefix",
			chartName: "chartA",
			version:   "1.0.0",
			wantPath:  chartAFile,
		},
		{
			name:      "config omits v; file on disk has v prefix",
			chartName: "chartB",
			version:   "2.0.0",
			wantPath:  chartBFile,
		},
		{
			name:      "config has v; file on disk has no v prefix",
			chartName: "chartA",
			version:   "v1.0.0",
			wantPath:  chartAFile,
		},
		{
			name:      "neither candidate exists returns error",
			chartName: "missing",
			version:   "9.9.9",
			wantErr:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveChartPath(dir, tc.chartName, tc.version)
			if tc.wantErr {
				assert.Error(t, err)
				// Both attempted candidate paths must appear in the error so
				// callers can diagnose which filenames were probed.
				assert.Contains(t, err.Error(), fmt.Sprintf("%s-%s.tgz", tc.chartName, tc.version))
				altVersion := "v" + tc.version
				if strings.HasPrefix(tc.version, "v") {
					altVersion = strings.TrimPrefix(tc.version, "v")
				}
				assert.Contains(t, err.Error(), fmt.Sprintf("%s-%s.tgz", tc.chartName, altVersion))
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantPath, got)
		})
	}
}

// TestHelmImageCollectorVPrefixDiskToMirror ensures that the disk-to-mirror
// collector succeeds even when the chart tarball on disk was saved by the Helm
// downloader using a "v"-prefixed version (e.g. podinfo-v5.0.0.tgz) while the
// ImageSetConfiguration specifies the version without the prefix (5.0.0), or
// vice-versa.
func TestHelmImageCollectorVPrefixDiskToMirror(t *testing.T) {
	log := clog.New("trace")
	ctx := context.Background()

	tests := []struct {
		name           string
		configVersion  string
		diskVersion    string
		expectedImages []v2alpha1.CopyImageSchema
	}{
		{
			name:          "config without v; disk file has v prefix",
			configVersion: "5.0.0",
			diskVersion:   "v5.0.0",
			expectedImages: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/stefanprodan/podinfo:5.0.0",
					Destination: testDest + "/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
		},
		{
			name:          "config with v; disk file has no v prefix",
			configVersion: "v5.0.0",
			diskVersion:   "5.0.0",
			expectedImages: []v2alpha1.CopyImageSchema{
				{
					Source:      consts.DockerProtocol + testLocalStorageFQDN + "/stefanprodan/podinfo:5.0.0",
					Destination: testDest + "/stefanprodan/podinfo:5.0.0",
					Origin:      consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0",
					Type:        v2alpha1.TypeHelmImage,
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			workingDir, err := prepareFolder(t.TempDir())
			assert.NoError(t, err)

			helmCfg := v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{
						Name: "podinfo",
						URL:  "https://stefanprodan.github.io/podinfo",
						Charts: []v2alpha1.Chart{
							{Name: "podinfo", Version: tc.configVersion},
						},
					},
				},
			}

			testCfg := v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{Helm: helmCfg},
				},
			}

			_, srcOpts := mirror.ImageSrcFlags(nil, nil, nil, "src-", "screds")
			opts := mirror.CopyOptions{
				Mode:             mirror.DiskToMirror,
				Global:           &mirror.GlobalOptions{WorkingDir: workingDir},
				LocalStorageFQDN: testLocalStorageFQDN,
				Destination:      testDest,
				SrcImage:         srcOpts,
			}

			New(log, testCfg, opts, nil, nil, nil)

			// Place the chart on disk using the downloader-supplied version
			// string (which may differ from what the config specifies).
			diskFile := filepath.Join(tempChartDir, fmt.Sprintf("podinfo-%s.tgz", tc.diskVersion))
			assert.NoError(t, copy.Copy(filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz"), diskFile))

			helmCollector := lsc
			imgs, err := helmCollector.HelmImageCollector(ctx)

			assert.NoError(t, err)
			assert.ElementsMatch(t, tc.expectedImages, imgs.AllImages)
		})
	}
}

func prepareDiskToMirror(testCase testCase) error {
	for _, repo := range testCase.helmConfig.Repositories {
		var err error
		var charts []v2alpha1.Chart
		charts = repo.Charts

		if charts == nil {
			namespace := getNamespaceFromURL(repo.URL)
			copyIndex(namespace)

			charts, err = getChartsFromIndex(repo.URL, helmrepo.IndexFile{})
			if err != nil {
				return err
			}
		}

		for _, chart := range charts {
			copyChart(chart.Name, chart.Version)
		}
	}

	return nil
}

type recordingHTTPClient struct {
	requestedURL string
	statusCode   int
	body         string
}

func (c *recordingHTTPClient) Get(url string) (*http.Response, error) {
	c.requestedURL = url
	statusCode := c.statusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	body := c.body
	if body == "" {
		body = "apiVersion: v1\nentries:\n  podinfo:\n  - name: podinfo\n    version: 5.0.0\n    urls:\n    - podinfo-5.0.0.tgz\n"
	}
	return &http.Response{
		StatusCode: statusCode,
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func copyChart(ref, version string) string {
	tgzFileName := fmt.Sprintf("%s-%s.tgz", path.Base(ref), version)
	copy.Copy(filepath.Join(testChartsDataPath, tgzFileName), filepath.Join(tempChartDir, tgzFileName))

	return tgzFileName
}

func copyIndex(namespace string) {
	copy.Copy(filepath.Join(testIndexesDataPath, namespace, helmIndexFile), filepath.Join(tempIndexesDir, namespace, helmIndexFile))
}

func (m MockIndexDownloader) DownloadIndexFile() (string, error) {
	return "", nil
}

func (m MockChartDownloader) DownloadTo(ref, version, dest string) (string, any, error) {
	tgzFileName := copyChart(ref, version)

	return filepath.Join(tempChartDir, tgzFileName), "", nil
}

func (m MockHttpClient) Get(url string) (resp *http.Response, err error) {
	ns := getNamespaceFromURL(url)

	response := http.Response{StatusCode: http.StatusOK}

	data, err := os.ReadFile(filepath.Join(testIndexesDataPath, ns, helmIndexFile))
	if err != nil {
		return &http.Response{StatusCode: http.StatusInternalServerError}, err
	}

	response.Body = io.NopCloser(bytes.NewReader(data))

	return &response, nil
}

func prepareFolder(tempDir string) (string, error) {
	workingDir := filepath.Join(tempDir, "working-dir")
	tempChartDir = filepath.Join(workingDir, helmDir, helmChartDir)
	tempIndexesDir = filepath.Join(workingDir, helmDir, helmIndexesDir)

	if err := folder.CreateFolders(tempChartDir, tempIndexesDir); err != nil {
		return "", err
	}

	return workingDir, nil
}

// TestHelmCopyBatchTagDigestCollision reproduces OCPBUGS-105878 for helm images: two
// chart-referenced images share the same repository and tag but pin different digests.
// mirrorToDisk must key the cache by digest (distinct destinations, so the archive keeps
// both digests' blobs) while diskToMirror reads each digest back from the cache and
// pushes both to the shared human tag at the destination.
func TestHelmCopyBatchTagDigestCollision(t *testing.T) {
	log := clog.New("trace")

	const (
		digestA = "1ce8c0187c8fe6b4be327dc848b8baf062ce1baa5096b4f5d955893d126d5b58"
		digestB = "1b8392488dabcf78c82c72866d34edf6ef3d5bfb6ec00c81a377486a90d3d9ad"
	)
	imgA := "registry.k8s.io/ingress-nginx/controller:v1.12.1@sha256:" + digestA
	imgB := "registry.k8s.io/ingress-nginx/controller:v1.12.1@sha256:" + digestB

	images := []v2alpha1.RelatedImage{
		{Image: imgA, Type: v2alpha1.TypeHelmImage},
		{Image: imgB, Type: v2alpha1.TypeHelmImage},
	}

	t.Run("mirrorToDisk keys the cache by digest (no collision)", func(t *testing.T) {
		lsc = &LocalStorageCollector{
			Log: log,
			Opts: mirror.CopyOptions{
				Mode:             mirror.MirrorToDisk,
				LocalStorageFQDN: testLocalStorageFQDN,
			},
		}
		expected := []v2alpha1.CopyImageSchema{
			{
				Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller@sha256:" + digestA,
				Destination: consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digestA,
				Origin:      consts.DockerProtocol + imgA,
				Type:        v2alpha1.TypeHelmImage,
			},
			{
				Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller@sha256:" + digestB,
				Destination: consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digestB,
				Origin:      consts.DockerProtocol + imgB,
				Type:        v2alpha1.TypeHelmImage,
			},
		}
		res, err := prepareM2DCopyBatch(images)
		assert.NoError(t, err)
		assert.ElementsMatch(t, expected, res)
		assert.Len(t, res, 2)
		assert.NotEqual(t, res[0].Destination, res[1].Destination, "cache destinations must not collide")
	})

	t.Run("diskToMirror reads each digest from the cache, pushes both to the human tag", func(t *testing.T) {
		lsc = &LocalStorageCollector{
			Log: log,
			Opts: mirror.CopyOptions{
				Mode:             mirror.DiskToMirror,
				LocalStorageFQDN: testLocalStorageFQDN,
				Destination:      consts.DockerProtocol + "mirror.acme.com",
			},
		}
		expected := []v2alpha1.CopyImageSchema{
			{
				Source:      consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digestA,
				Destination: consts.DockerProtocol + "mirror.acme.com/ingress-nginx/controller:v1.12.1",
				Origin:      consts.DockerProtocol + imgA,
				Type:        v2alpha1.TypeHelmImage,
			},
			{
				Source:      consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digestB,
				Destination: consts.DockerProtocol + "mirror.acme.com/ingress-nginx/controller:v1.12.1",
				Origin:      consts.DockerProtocol + imgB,
				Type:        v2alpha1.TypeHelmImage,
			},
		}
		res, err := prepareD2MCopyBatch(images, false)
		assert.NoError(t, err)
		assert.ElementsMatch(t, expected, res)
		assert.Len(t, res, 2)
		assert.NotEqual(t, res[0].Source, res[1].Source, "cache sources must be distinct per digest")
		assert.Equal(t, res[0].Destination, res[1].Destination, "both digests push to the shared human tag")
	})
}

// TestHelmCopyBatchSameDigestDifferentTags covers the inverse of OCPBUGS-105878 for helm
// images: two chart-referenced images share the same digest but carry different tags. The
// digest-keyed cache is content-addressed, so both share a single cache entry, while
// diskToMirror recreates BOTH human tags at the destination pointing to that one digest.
func TestHelmCopyBatchSameDigestDifferentTags(t *testing.T) {
	log := clog.New("trace")

	const digest = "1ce8c0187c8fe6b4be327dc848b8baf062ce1baa5096b4f5d955893d126d5b58"
	imgA := "registry.k8s.io/ingress-nginx/controller:tag-one@sha256:" + digest
	imgB := "registry.k8s.io/ingress-nginx/controller:tag-two@sha256:" + digest

	images := []v2alpha1.RelatedImage{
		{Image: imgA, Type: v2alpha1.TypeHelmImage},
		{Image: imgB, Type: v2alpha1.TypeHelmImage},
	}

	t.Run("mirrorToDisk shares a single digest-keyed cache entry", func(t *testing.T) {
		lsc = &LocalStorageCollector{
			Log: log,
			Opts: mirror.CopyOptions{
				Mode:             mirror.MirrorToDisk,
				LocalStorageFQDN: testLocalStorageFQDN,
			},
		}
		expected := []v2alpha1.CopyImageSchema{
			{
				Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller@sha256:" + digest,
				Destination: consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digest,
				Origin:      consts.DockerProtocol + imgA,
				Type:        v2alpha1.TypeHelmImage,
			},
			{
				Source:      consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller@sha256:" + digest,
				Destination: consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digest,
				Origin:      consts.DockerProtocol + imgB,
				Type:        v2alpha1.TypeHelmImage,
			},
		}
		res, err := prepareM2DCopyBatch(images)
		assert.NoError(t, err)
		assert.ElementsMatch(t, expected, res)
		assert.Len(t, res, 2)
		assert.Equal(t, res[0].Destination, res[1].Destination, "same digest must share one cache entry")
	})

	t.Run("diskToMirror recreates both tags from the shared cache entry", func(t *testing.T) {
		lsc = &LocalStorageCollector{
			Log: log,
			Opts: mirror.CopyOptions{
				Mode:             mirror.DiskToMirror,
				LocalStorageFQDN: testLocalStorageFQDN,
				Destination:      consts.DockerProtocol + "mirror.acme.com",
			},
		}
		expected := []v2alpha1.CopyImageSchema{
			{
				Source:      consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digest,
				Destination: consts.DockerProtocol + "mirror.acme.com/ingress-nginx/controller:tag-one",
				Origin:      consts.DockerProtocol + imgA,
				Type:        v2alpha1.TypeHelmImage,
			},
			{
				Source:      consts.DockerProtocol + testLocalStorageFQDN + "/ingress-nginx/controller:sha256-" + digest,
				Destination: consts.DockerProtocol + "mirror.acme.com/ingress-nginx/controller:tag-two",
				Origin:      consts.DockerProtocol + imgB,
				Type:        v2alpha1.TypeHelmImage,
			},
		}
		res, err := prepareD2MCopyBatch(images, false)
		assert.NoError(t, err)
		assert.ElementsMatch(t, expected, res)
		assert.Len(t, res, 2)
		assert.Equal(t, res[0].Source, res[1].Source, "both tags are read from the one shared cache entry")
		assert.NotEqual(t, res[0].Destination, res[1].Destination, "both distinct tags must be recreated")
	})
}

func TestIsHelmTestHook(t *testing.T) {
	tests := []struct {
		name string
		hook *helmrelease.Hook
		want bool
	}{
		{
			name: "nil hook",
			hook: nil,
			want: false,
		},
		{
			name: "empty events",
			hook: &helmrelease.Hook{},
			want: false,
		},
		{
			name: "test-only hook",
			hook: &helmrelease.Hook{Events: []helmrelease.HookEvent{helmrelease.HookTest}},
			want: true,
		},
		{
			name: "lifecycle hook",
			hook: &helmrelease.Hook{Events: []helmrelease.HookEvent{helmrelease.HookPreInstall, helmrelease.HookPreUpgrade}},
			want: false,
		},
		{
			name: "mixed test and lifecycle hook",
			hook: &helmrelease.Hook{Events: []helmrelease.HookEvent{helmrelease.HookTest, helmrelease.HookPreInstall}},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isHelmTestHook(tc.hook))
		})
	}
}

func TestShouldSkipHook(t *testing.T) {
	testOnlyHook := &helmrelease.Hook{Events: []helmrelease.HookEvent{helmrelease.HookTest}}
	lifecycleHook := &helmrelease.Hook{Events: []helmrelease.HookEvent{helmrelease.HookPreInstall}}
	mixedHook := &helmrelease.Hook{Events: []helmrelease.HookEvent{helmrelease.HookTest, helmrelease.HookPostUpgrade}}

	tests := []struct {
		name      string
		hook      *helmrelease.Hook
		skipHooks v2alpha1.HelmSkipHooks
		wantSkip  bool
	}{
		{name: "nil hook always skipped", hook: nil, skipHooks: v2alpha1.HelmSkipHooksNone, wantSkip: true},
		{name: "unset skips test-only", hook: testOnlyHook, skipHooks: "", wantSkip: true},
		{name: "unset keeps lifecycle", hook: lifecycleHook, skipHooks: "", wantSkip: false},
		{name: "unset keeps mixed", hook: mixedHook, skipHooks: "", wantSkip: false},
		{name: "test skips test-only", hook: testOnlyHook, skipHooks: v2alpha1.HelmSkipHooksTest, wantSkip: true},
		{name: "test keeps lifecycle", hook: lifecycleHook, skipHooks: v2alpha1.HelmSkipHooksTest, wantSkip: false},
		{name: "test keeps mixed", hook: mixedHook, skipHooks: v2alpha1.HelmSkipHooksTest, wantSkip: false},
		{name: "none keeps test-only", hook: testOnlyHook, skipHooks: v2alpha1.HelmSkipHooksNone, wantSkip: false},
		{name: "none keeps lifecycle", hook: lifecycleHook, skipHooks: v2alpha1.HelmSkipHooksNone, wantSkip: false},
		{name: "none keeps mixed", hook: mixedHook, skipHooks: v2alpha1.HelmSkipHooksNone, wantSkip: false},
		{name: "all skips test-only", hook: testOnlyHook, skipHooks: v2alpha1.HelmSkipHooksAll, wantSkip: true},
		{name: "all skips lifecycle", hook: lifecycleHook, skipHooks: v2alpha1.HelmSkipHooksAll, wantSkip: true},
		{name: "all skips mixed", hook: mixedHook, skipHooks: v2alpha1.HelmSkipHooksAll, wantSkip: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantSkip, shouldSkipHook(tc.hook, tc.skipHooks))
		})
	}
}

func TestUniqueRelatedImages(t *testing.T) {
	t.Run("empty slice", func(t *testing.T) {
		assert.Empty(t, uniqueRelatedImages(nil))
		assert.Empty(t, uniqueRelatedImages([]v2alpha1.RelatedImage{}))
	})

	t.Run("removes duplicates preserving order", func(t *testing.T) {
		in := []v2alpha1.RelatedImage{
			{Image: "docker://registry.example.com/app:v1", Type: v2alpha1.TypeHelmImage},
			{Image: "docker://registry.example.com/hook:v1", Type: v2alpha1.TypeHelmImage},
			{Image: "docker://registry.example.com/app:v1", Type: v2alpha1.TypeHelmImage},
			{Image: "docker://registry.example.com/hook:v1", Type: v2alpha1.TypeHelmImage},
			{Image: "docker://registry.example.com/other:v2", Type: v2alpha1.TypeHelmImage},
		}
		want := []v2alpha1.RelatedImage{
			{Image: "docker://registry.example.com/app:v1", Type: v2alpha1.TypeHelmImage},
			{Image: "docker://registry.example.com/hook:v1", Type: v2alpha1.TypeHelmImage},
			{Image: "docker://registry.example.com/other:v2", Type: v2alpha1.TypeHelmImage},
		}
		assert.Equal(t, want, uniqueRelatedImages(in))
	})
}

func TestGetHelmTemplatesSkipHooks(t *testing.T) {
	ch := &helmchart.Chart{
		Metadata: &helmchart.Metadata{
			Name:       "hooks-test",
			Version:    "1.0.0",
			APIVersion: helmchart.APIVersionV2,
		},
		Templates: []*helmchart.File{
			{
				Name: "templates/deployment.yaml",
				Data: []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: main-app
spec:
  template:
    spec:
      containers:
        - name: app
          image: registry.example.com/app:1.0.0
`),
			},
			{
				Name: "templates/pre-install-job.yaml",
				Data: []byte(`apiVersion: batch/v1
kind: Job
metadata:
  name: pre-install-job
  annotations:
    "helm.sh/hook": pre-install
spec:
  template:
    spec:
      containers:
        - name: migrate
          image: registry.example.com/pre-install:1.0.0
`),
			},
			{
				Name: "templates/mixed-hook-job.yaml",
				Data: []byte(`apiVersion: batch/v1
kind: Job
metadata:
  name: mixed-hook-job
  annotations:
    "helm.sh/hook": test,post-upgrade
spec:
  template:
    spec:
      containers:
        - name: verify
          image: registry.example.com/mixed-hook:1.0.0
`),
			},
			{
				Name: "templates/test-pod.yaml",
				Data: []byte(`apiVersion: v1
kind: Pod
metadata:
  name: test-pod
  annotations:
    "helm.sh/hook": test
spec:
  containers:
    - name: test
      image: registry.example.com/test-only:1.0.0
`),
			},
			{
				Name: "templates/test-success-pod.yaml",
				Data: []byte(`apiVersion: v1
kind: Pod
metadata:
  name: test-success-pod
  annotations:
    "helm.sh/hook": test-success
spec:
  containers:
    - name: test-legacy
      image: registry.example.com/test-legacy:1.0.0
`),
			},
		},
	}

	lsc = &LocalStorageCollector{Log: clog.New("trace")}

	extractImages := func(t *testing.T, templates string) []string {
		t.Helper()
		var got []string
		for _, doc := range bytes.Split([]byte(templates), []byte("\n---\n")) {
			imgs, err := findImages(doc, getImagesPath()...)
			require.NoError(t, err)
			for _, img := range imgs {
				got = append(got, img.Image)
			}
		}
		return got
	}

	tests := []struct {
		name      string
		skipHooks v2alpha1.HelmSkipHooks
		wantImgs  []string
		wantErr   bool
	}{
		{
			name:      "default (unset) includes lifecycle and mixed hooks, skips test-only hooks",
			skipHooks: "",
			wantImgs: []string{
				consts.DockerProtocol + "registry.example.com/app:1.0.0",
				consts.DockerProtocol + "registry.example.com/pre-install:1.0.0",
				consts.DockerProtocol + "registry.example.com/mixed-hook:1.0.0",
			},
		},
		{
			name:      "test includes lifecycle and mixed hooks, skips test-only hooks",
			skipHooks: v2alpha1.HelmSkipHooksTest,
			wantImgs: []string{
				consts.DockerProtocol + "registry.example.com/app:1.0.0",
				consts.DockerProtocol + "registry.example.com/pre-install:1.0.0",
				consts.DockerProtocol + "registry.example.com/mixed-hook:1.0.0",
			},
		},
		{
			name:      "none includes all hooks including test and legacy test-success hooks",
			skipHooks: v2alpha1.HelmSkipHooksNone,
			wantImgs: []string{
				consts.DockerProtocol + "registry.example.com/app:1.0.0",
				consts.DockerProtocol + "registry.example.com/pre-install:1.0.0",
				consts.DockerProtocol + "registry.example.com/mixed-hook:1.0.0",
				consts.DockerProtocol + "registry.example.com/test-only:1.0.0",
				consts.DockerProtocol + "registry.example.com/test-legacy:1.0.0",
			},
		},
		{
			name:      "all skips all hooks",
			skipHooks: v2alpha1.HelmSkipHooksAll,
			wantImgs: []string{
				consts.DockerProtocol + "registry.example.com/app:1.0.0",
			},
		},
		{
			name:      "invalid skipHooks returns error",
			skipHooks: "invalid",
			wantErr:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			templates, err := getHelmTemplates(ch, tc.skipHooks)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.wantImgs, extractImages(t, templates))
		})
	}
}

func TestHelmImageCollectorSkipHooks(t *testing.T) {
	log := clog.New("trace")
	ctx := context.Background()

	const (
		ingressControllerOrigin = consts.DockerProtocol + "registry.k8s.io/ingress-nginx/controller:v1.12.1@sha256:d2fbc4ec70d8aa2050dd91a91506e998765e86c96f32cffb56c503c9c34eed5b"
		ingressCertgenOrigin    = consts.DockerProtocol + "registry.k8s.io/ingress-nginx/kube-webhook-certgen:v1.5.2@sha256:e8825994b7a2c7497375a9b945f386506ca6a3eda80b89b74ef2db743f66a5ea"
		podinfoAppOrigin        = consts.DockerProtocol + "ghcr.io/stefanprodan/podinfo:5.0.0"
		podinfoCurlTestOrigin   = consts.DockerProtocol + "curlimages/curl:7.69.0"
	)

	tests := []struct {
		name        string
		mode        string
		helmConfig  v2alpha1.Helm
		wantOrigins []string
		mustInclude []string
	}{
		{
			name: "helm skipHooks=all skips lifecycle hooks on local chart (M2D)",
			mode: mirror.MirrorToDisk,
			helmConfig: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksAll,
				Local: []v2alpha1.Chart{
					{Name: "ingress-nginx", Path: filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz")},
				},
			},
			wantOrigins: []string{ingressControllerOrigin},
		},
		{
			name: "helm skipHooks=all skips lifecycle hooks on local chart (D2M)",
			mode: mirror.DiskToMirror,
			helmConfig: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksAll,
				Local: []v2alpha1.Chart{
					{Name: "ingress-nginx", Path: filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz")},
				},
			},
			wantOrigins: []string{ingressControllerOrigin},
		},
		{
			name: "chart skipHooks=test overrides helm skipHooks=all on local chart",
			mode: mirror.MirrorToDisk,
			helmConfig: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksAll,
				Local: []v2alpha1.Chart{
					{
						Name:      "ingress-nginx",
						Path:      filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz"),
						SkipHooks: v2alpha1.HelmSkipHooksTest,
					},
				},
			},
			wantOrigins: []string{ingressControllerOrigin, ingressCertgenOrigin},
		},
		{
			name: "chart skipHooks=all overrides default on local chart",
			mode: mirror.MirrorToMirror,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{
						Name:      "ingress-nginx",
						Path:      filepath.Join(testChartsDataPath, "ingress-nginx-4.12.1.tgz"),
						SkipHooks: v2alpha1.HelmSkipHooksAll,
					},
				},
			},
			wantOrigins: []string{ingressControllerOrigin},
		},
		{
			name: "helm skipHooks=none includes podinfo test-success hooks",
			mode: mirror.MirrorToDisk,
			helmConfig: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksNone,
				Local: []v2alpha1.Chart{
					{Name: "podinfo", Path: filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz")},
				},
			},
			mustInclude: []string{podinfoAppOrigin, podinfoCurlTestOrigin},
		},
		{
			name: "chart skipHooks=test overrides helm skipHooks=none on repository chart",
			mode: mirror.MirrorToDisk,
			helmConfig: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksNone,
				Repositories: []v2alpha1.Repository{
					{
						Name: "podinfo",
						URL:  "https://stefanprodan.github.io/podinfo",
						Charts: []v2alpha1.Chart{
							{Name: "podinfo", Version: "5.0.0", SkipHooks: v2alpha1.HelmSkipHooksTest},
						},
					},
				},
			},
			wantOrigins: []string{podinfoAppOrigin},
		},
		{
			name: "chart skipHooks=none overrides default on repository chart (D2M)",
			mode: mirror.DiskToMirror,
			helmConfig: v2alpha1.Helm{
				Repositories: []v2alpha1.Repository{
					{
						Name: "podinfo",
						URL:  "https://stefanprodan.github.io/podinfo",
						Charts: []v2alpha1.Chart{
							{Name: "podinfo", Version: "5.0.0", SkipHooks: v2alpha1.HelmSkipHooksNone},
						},
					},
				},
			},
			mustInclude: []string{podinfoAppOrigin, podinfoCurlTestOrigin},
		},
		{
			name: "repository omitting charts inherits helm skipHooks=none",
			mode: mirror.MirrorToDisk,
			helmConfig: v2alpha1.Helm{
				SkipHooks: v2alpha1.HelmSkipHooksNone,
				Repositories: []v2alpha1.Repository{
					{Name: "example", URL: "https://example.test/charts"},
				},
			},
			mustInclude: []string{podinfoAppOrigin, podinfoCurlTestOrigin},
		},
		{
			name: "duplicate images across charts are deduplicated",
			mode: mirror.MirrorToDisk,
			helmConfig: v2alpha1.Helm{
				Local: []v2alpha1.Chart{
					{Name: "podinfo-1", Path: filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz")},
					{Name: "podinfo-2", Path: filepath.Join(testChartsDataPath, "podinfo-5.0.0.tgz")},
				},
			},
			wantOrigins: []string{podinfoAppOrigin},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			workingDir, err := prepareFolder(t.TempDir())
			require.NoError(t, err)

			_, srcOpts := mirror.ImageSrcFlags(nil, nil, nil, "src-", "screds")
			opts := mirror.CopyOptions{
				Mode:             tc.mode,
				Global:           &mirror.GlobalOptions{WorkingDir: workingDir},
				LocalStorageFQDN: testLocalStorageFQDN,
				Destination:      testDest,
				SrcImage:         srcOpts,
			}

			testCfg := v2alpha1.ImageSetConfiguration{
				ImageSetConfigurationSpec: v2alpha1.ImageSetConfigurationSpec{
					Mirror: v2alpha1.Mirror{Helm: tc.helmConfig},
				},
			}

			var httpClient webClient = MockHttpClient{}
			if len(tc.helmConfig.Repositories) > 0 && tc.helmConfig.Repositories[0].URL == "https://example.test/charts" {
				httpClient = &recordingHTTPClient{}
			}

			collector := New(log, testCfg, opts, MockIndexDownloader{}, MockChartDownloader{}, httpClient)
			if tc.mode == mirror.DiskToMirror {
				require.NoError(t, prepareDiskToMirror(testCase{helmConfig: tc.helmConfig}))
			}

			cs, err := collector.HelmImageCollector(ctx)
			require.NoError(t, err)

			gotOrigins := make([]string, 0, len(cs.AllImages))
			for _, img := range cs.AllImages {
				gotOrigins = append(gotOrigins, img.Origin)
			}

			if len(tc.wantOrigins) > 0 {
				assert.ElementsMatch(t, tc.wantOrigins, gotOrigins)
			}
			for _, want := range tc.mustInclude {
				assert.Contains(t, gotOrigins, want)
			}
		})
	}
}
