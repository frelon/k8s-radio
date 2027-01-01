
# YEAR defines the year value used for substituting the YEAR placeholder in the boilerplate header.
IMG ?= controller:dev
DRA_IMG ?= dra-driver:dev
RTLSDR_IMG ?= rtl-sdr:dev
HACKRF_IMG ?= hackrf:dev
FT8BEACON_IMG ?= ft8beacon:dev
CWBEACON_IMG ?= cwbeacon:dev
SSTVBEACON_IMG ?= sstvbeacon:dev
YEAR ?= $(shell date +%Y)

KIND_NAME ?= kind-radio
# ENVTEST_K8S_VERSION refers to the version of kubebuilder assets to be downloaded by envtest binary.
ENVTEST_K8S_VERSION = 1.38.0

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=manager-role crd:allowDangerousTypes=true webhook paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" go test ./... -coverprofile cover.out

KIND_CLUSTER ?= k8s-radio-test-e2e

.PHONY: setup-test-e2e
setup-test-e2e: ## Set up a Kind cluster for e2e tests if it does not exist
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@case "$$($(KIND) get clusters)" in \
		*"$(KIND_CLUSTER)"*) \
			echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation." ;; \
		*) \
			echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
			$(KIND) create cluster --name $(KIND_CLUSTER) ;; \
	esac

.PHONY: test-e2e
test-e2e: setup-test-e2e install-cert-manager manifests generate fmt vet ## Run the e2e tests. Expected an isolated environment using Kind.
	KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test -tags=e2e ./test/e2e/ -v -ginkgo.v
	$(MAKE) cleanup-test-e2e

.PHONY: cleanup-test-e2e
cleanup-test-e2e: ## Tear down the Kind cluster used for e2e tests
	@$(KIND) delete cluster --name $(KIND_CLUSTER)

GOLANGCI_LINT_VERSION ?= v2.15.0
HADOLINT_VERSION ?= v2.17.0

.PHONY: lint
lint: golangci-lint hadolint ## Run Go and Dockerfile linters.
	$(GOLANGCI_LINT) run

.PHONY: lint-fix
lint-fix: golangci-lint hadolint ## Run Go linter fixes and Dockerfile lint checks.
	$(GOLANGCI_LINT) run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

.PHONY: hadolint
hadolint: ## Run hadolint on Dockerfiles.
	@mkdir -p "$(dir $(HADOLINT))"
	@if [ ! -x "$(HADOLINT)" ] || ! "$(HADOLINT)" --version 2>/dev/null | grep -q "$(patsubst v%,%,$(HADOLINT_VERSION))"; then \
		os="$$(uname -s | tr '[:upper:]' '[:lower:]')"; \
		arch="$$(uname -m)"; \
		case "$$arch" in \
			x86_64|amd64) arch=x86_64 ;; \
			aarch64|arm64) arch=arm64 ;; \
			*) echo "Unsupported architecture: $$arch" >&2; exit 1 ;; \
		esac; \
		case "$$os" in \
			linux|darwin) ;; \
			*) echo "Unsupported operating system: $$os" >&2; exit 1 ;; \
		esac; \
		echo "Downloading hadolint $(HADOLINT_VERSION)"; \
		curl -fsSL "https://github.com/hadolint/hadolint/releases/download/$(HADOLINT_VERSION)/hadolint-$$os-$$arch" -o "$(HADOLINT)".tmp; \
		chmod +x "$(HADOLINT)".tmp; \
		mv "$(HADOLINT)".tmp "$(HADOLINT)"; \
	fi
	$(HADOLINT) Dockerfile*

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager ./cmd/manager
	go build -o bin/dra-driver ./cmd/dra-driver

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/manager

.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build --load -t ${IMG} .
	$(CONTAINER_TOOL) build --load -t ${DRA_IMG} -f Dockerfile.dra-driver .
	$(CONTAINER_TOOL) build --load -t ${RTLSDR_IMG} -f Dockerfile.rtl-sdr .
	$(CONTAINER_TOOL) build --load -t ${HACKRF_IMG} -f Dockerfile.hackrf .
	$(CONTAINER_TOOL) build --load -t ${FT8BEACON_IMG} -f Dockerfile.ft8beacon .
	$(CONTAINER_TOOL) build --load -t ${CWBEACON_IMG} -f Dockerfile.cwbeacon .
	$(CONTAINER_TOOL) build --load -t ${SSTVBEACON_IMG} -f Dockerfile.sstvbeacon .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}
	$(CONTAINER_TOOL) push ${DRA_IMG}
	$(CONTAINER_TOOL) push ${RTLSDR_IMG}
	$(CONTAINER_TOOL) push ${HACKRF_IMG}
	$(CONTAINER_TOOL) push ${FT8BEACON_IMG}
	$(CONTAINER_TOOL) push ${CWBEACON_IMG}
	$(CONTAINER_TOOL) push ${SSTVBEACON_IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	- $(CONTAINER_TOOL) buildx create --name project-v3-builder
	$(CONTAINER_TOOL) buildx use project-v3-builder
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${IMG} -f Dockerfile .
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${DRA_IMG} -f Dockerfile.dra-driver .
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${RTLSDR_IMG} -f Dockerfile.rtl-sdr .
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${HACKRF_IMG} -f Dockerfile.hackrf .
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${FT8BEACON_IMG} -f Dockerfile.ft8beacon .
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${CWBEACON_IMG} -f Dockerfile.cwbeacon .
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --tag ${SSTVBEACON_IMG} -f Dockerfile.sstvbeacon .
	- $(CONTAINER_TOOL) buildx rm project-v3-builder

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: cluster
cluster: 
	$(KIND) create cluster --config=.kind.yaml --name=$(KIND_NAME)

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	$(KUSTOMIZE) build config/crd | $(KUBECTL) apply -f -

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	$(KUSTOMIZE) build config/crd | $(KUBECTL) delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: cluster-load
cluster-load: docker-build ## Load images into kind cluster.
	$(KIND) load docker-image ${IMG} --name=$(KIND_NAME)
	$(KIND) load docker-image ${DRA_IMG} --name=$(KIND_NAME)
	$(KIND) load docker-image ${RTLSDR_IMG} --name=$(KIND_NAME)
	$(KIND) load docker-image ${HACKRF_IMG} --name=$(KIND_NAME)
	$(KIND) load docker-image ${FT8BEACON_IMG} --name=$(KIND_NAME)
	$(KIND) load docker-image ${CWBEACON_IMG} --name=$(KIND_NAME)
	$(KIND) load docker-image ${SSTVBEACON_IMG} --name=$(KIND_NAME)

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	@echo "RTLSDR_IMG=${RTLSDR_IMG}" > config/manager/.env
	@echo "HACKRF_IMG=${HACKRF_IMG}" >> config/manager/.env
	@echo "FT8BEACON_IMG=${FT8BEACON_IMG}" >> config/manager/.env
	@echo "CWBEACON_IMG=${CWBEACON_IMG}" >> config/manager/.env
	@echo "SSTVBEACON_IMG=${SSTVBEACON_IMG}" >> config/manager/.env
	cd config/manager && $(KUSTOMIZE) edit set image controller=${IMG}
	cd config/dra && $(KUSTOMIZE) edit set image dra-driver=${DRA_IMG}
	$(KUSTOMIZE) build config/all | $(KUBECTL) apply -f -
	# Wait for the manager (webhook server) before creating resources that
	# pass through the admission webhooks.
	$(KUBECTL) wait --for=condition=Available deployment/k8s-radio-controller-manager -n k8s-radio-system --timeout=120s

.PHONY: deploy-samples
deploy-samples: manifests kustomize ## Deploy samples to the K8s cluster specified in ~/.kube/config.
	$(KUSTOMIZE) build config/samples | $(KUBECTL) apply -f -

.PHONY: undeploy
undeploy: ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	$(KUSTOMIZE) build config/all | $(KUBECTL) delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: undeploy-samples
undeploy-samples: ## Undeploy samples from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	$(KUSTOMIZE) build config/samples | $(KUBECTL) delete --ignore-not-found=$(ignore-not-found) -f -

CERT_MANAGER_URL = https://github.com/cert-manager/cert-manager/releases/download/v1.18.2/cert-manager.yaml

.PHONY: install-cert-manager
install-cert-manager: ## Install cert-manager into the K8s cluster (required by webhooks).
	$(KUBECTL) apply -f $(CERT_MANAGER_URL)
	$(KUBECTL) wait --for=condition=Available deployment --all -n cert-manager --timeout=300s

.PHONY: uninstall-cert-manager
uninstall-cert-manager: ## Remove cert-manager from the K8s cluster.
	$(KUBECTL) delete --ignore-not-found=true -f $(CERT_MANAGER_URL)

##@ Build Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint
HADOLINT ?= $(LOCALBIN)/hadolint

## Tool Versions
KUSTOMIZE_VERSION ?= v5.2.1
CONTROLLER_TOOLS_VERSION ?= v0.23.0

#ENVTEST_VERSION is the version of controller-runtime release branch to fetch the envtest setup script (i.e. release-0.20)
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?([0-9]+)\.([0-9]+).*/release-\1.\2/')

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@test -f .custom-gcl.yml && { \
		echo "Building custom golangci-lint with plugins..." && \
		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
	} || true

.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary. If wrong version is installed, it will be removed before downloading.
$(KUSTOMIZE): $(LOCALBIN)
	@if test -x $(LOCALBIN)/kustomize && ! $(LOCALBIN)/kustomize version | grep -q $(KUSTOMIZE_VERSION); then \
		echo "$(LOCALBIN)/kustomize version is not expected $(KUSTOMIZE_VERSION). Removing it before installing."; \
		rm -rf $(LOCALBIN)/kustomize; \
	fi
	test -s $(LOCALBIN)/kustomize || GOBIN=$(LOCALBIN) GO111MODULE=on go install sigs.k8s.io/kustomize/kustomize/v5@$(KUSTOMIZE_VERSION)

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary. If wrong version is installed, it will be overwritten.
$(CONTROLLER_GEN): $(LOCALBIN)
	test -s $(LOCALBIN)/controller-gen && $(LOCALBIN)/controller-gen --version | grep -q $(CONTROLLER_TOOLS_VERSION) || \
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

.PHONY: envtest
envtest: $(ENVTEST) ## Download envtest-setup locally if necessary.
$(ENVTEST): $(LOCALBIN)
	test -s $(LOCALBIN)/setup-envtest || GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest



# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f $(1) ;\
GOBIN=$(LOCALBIN) go install $${package} ;\
mv $(1) $(1)-$(3) ;\
} ;\
ln -sf $$(realpath $(1)-$(3)) $(1)
endef
