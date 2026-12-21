GO := go

ifdef OS_GIT_VERSION
	SOURCE_GIT_TAG := ${OS_GIT_VERSION}
endif

GOMODCACHE=$(shell $(GO) env GOMODCACHE)

BUILD_MACHINERY_VERSION=v0.0.0-20250414185254-3ce8e800ceda
BUILD_MACHINERY_PATH=github.com/openshift/build-machinery-go

$(shell $(GO) get -tool ${BUILD_MACHINERY_PATH}@${BUILD_MACHINERY_VERSION})

# Include the library makefile
include $(addprefix ${GOMODCACHE}/${BUILD_MACHINERY_PATH}@${BUILD_MACHINERY_VERSION}/make/, \
	golang.mk \
	targets/openshift/images.mk \
	targets/openshift/deps-gomod.mk \
)

GO_LD_EXTRAFLAGS=$(call version-ldflags,github.com/openshift/oc-mirror/v2/internal/pkg/version)

.PHONY: all test build clean

GO_MOD_FLAGS = -mod=readonly
GO_BUILD_PACKAGES := ./cmd/oc-mirror
GO_PACKAGE = github.com/openshift/oc-mirror/v2

# Due to the complexity of managing C cross-compiler toolchains, cross-building with CGO_ENABLED on the non-native architecture is not supported.
CGO_ENABLED ?= 0

LIBDM_BUILD_TAG = $(shell ./hack/libdm_tag.sh)
LIBSUBID_BUILD_TAG = $(shell ./hack/libsubid_tag.sh)
BTRFS_BUILD_TAG = $(shell ./hack/btrfs_tag.sh) $(shell ./hack/btrfs_installed_tag.sh)

# Use pure-Go OpenPGP
OPENPGP_TAG ?= containers_image_openpgp

ifeq ($(CGO_ENABLED), 0)
	override BTRFS_BUILD_TAG = exclude_graphdriver_devicemapper exclude_graphdriver_btrfs
endif

GO_BUILD_FLAGS = -tags "json1 $(BTRFS_BUILD_TAG) $(LIBDM_BUILD_TAG) $(LIBSUBID_BUILD_TAG) $(OPENPGP_TAG)"
GO_BUILD_BINDIR := ./bin
all: clean tidy build test

verify:
	golangci-lint run -c .golangci.yaml

vet:
	$(GO) vet $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) ./...

test-unit:
	mkdir -p tests/results
	$(GO) test $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) -short -coverprofile=tests/results/cover.out -race -count=1 ./internal/pkg/...

test-integration:
	mkdir -p tests/results-integration
	$(GO) test $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) -coverprofile=tests/results-integration/cover-additional.out -race -count=1 ./internal/pkg/... -run 'TestIntegrationAdditional$$'
	$(GO) test $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) -coverprofile=tests/results-integration/cover-release.out -race -count=1 ./internal/pkg/... -run 'TestIntegrationRelease$$'
	$(GO) test $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) -coverprofile=tests/results-integration/cover-additional.out -race -count=1 ./internal/pkg/... -run TestIntegrationAdditionalM2M
	$(GO) test $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) -coverprofile=tests/results-integration/cover-release.out -race -count=1 ./internal/pkg/... -run TestIntegrationReleaseM2M

.PHONY: test-integration-cli
test-integration-cli: build
	cd tests/integration && CGO_ENABLED=0 $(GO) test -tags containers_image_openpgp -v -count=1 -timeout 30m ./...

tidy:
	$(GO) mod tidy

sanity: tidy format vet
	git diff --exit-code
.PHONY: sanity

format: verify-gofmt

cover:
	$(GO) tool cover -html=tests/results/cover.out -o tests/results/cover.html

clean:
	@rm -f cmd/oc-mirror/oc-mirror-v1
	@rm -rf ./$(GO_BUILD_BINDIR)/*
	make -C v1 clean
.PHONY: clean

build:
	make -C v1 build
	@cp v1/$(GO_BUILD_BINDIR)/oc-mirror ./cmd/oc-mirror/data/oc-mirror-v1
	mkdir -p $(GO_BUILD_BINDIR)
	go build $(GO_MOD_FLAGS) $(GO_BUILD_FLAGS) $(GO_LD_FLAGS) -o $(GO_BUILD_BINDIR) ./...
.PHONY: build

# release-build builds the CLI in release mode: binaries carry the version from
# the VERSION file at the repository root instead of Git-derived metadata. It
# re-invokes make because OS_GIT_VERSION is consumed at Makefile parse time
# (the SOURCE_GIT_TAG mapping and the linker flags), so the inner build must
# see it from the start. Development builds keep using `build`.
release-build:
	@version="$$(tr -d '[:space:]' < VERSION 2>/dev/null)" && \
	printf '%s' "$$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$$' || \
	{ echo "invalid or missing VERSION file: expected vX.Y.Z" >&2; exit 1; } && \
	$(MAKE) --no-print-directory OS_GIT_VERSION="$$version" build
.PHONY: release-build

cross-build-linux-amd64:
	+@CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=amd64 $(MAKE) --no-print-directory build GO_BUILD_BINDIR=$(GO_BUILD_BINDIR)/linux-amd64
.PHONY: cross-build-linux-amd64

cross-build-linux-ppc64le:
	+@CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=ppc64le $(MAKE) --no-print-directory build GO_BUILD_BINDIR=$(GO_BUILD_BINDIR)/linux-ppc64le
.PHONY: cross-build-linux-ppc64le

cross-build-linux-s390x:
	+@CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=s390x $(MAKE) --no-print-directory build GO_BUILD_BINDIR=$(GO_BUILD_BINDIR)/linux-s390x
.PHONY: cross-build-linux-s390x

cross-build-linux-arm64:
	+@CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=arm64 $(MAKE) --no-print-directory build GO_BUILD_BINDIR=$(GO_BUILD_BINDIR)/linux-arm64
.PHONY: cross-build-linux-arm64

cross-build: cross-build-linux-amd64 cross-build-linux-ppc64le cross-build-linux-s390x cross-build-linux-arm64
.PHONY: cross-build
