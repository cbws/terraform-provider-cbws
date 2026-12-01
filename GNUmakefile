TEST?=$$(go list ./... |grep -v 'vendor')
GOFMT_FILES?=$$(find . -name '*.go' |grep -v vendor)
WEBSITE_REPO=github.com/hashicorp/terraform-website
PKG_NAME=cbws

default: build

# The public build. build-internal adds the resources only CBWS service
# producers can use, which is what a CBWS engineer usually wants installed.
build: fmtcheck
	go install

build-internal: fmtcheck
	go install -tags internal

# Both builds, since each registers a different set of resources.
test: fmtcheck
	echo $(TEST) | \
		xargs -t -n4 go test $(TESTARGS) -timeout=30s -parallel=4
	echo $(TEST) | \
		xargs -t -n4 go test -tags internal $(TESTARGS) -timeout=30s -parallel=4

# Acceptance tests run against the internal build, so every suite has its
# resources.
testacc: fmtcheck
	TF_ACC=1 go test -tags internal $(TEST) -v $(TESTARGS) -timeout 120m

# Acceptance tests against the OpenTofu CLI. TF_ACC_PROVIDER_HOST and
# TF_ACC_PROVIDER_NAMESPACE are required, not cosmetic: without them the test
# framework falls back to the legacy "-" provider namespace, which OpenTofu
# rejects. Set SUITE to narrow the run, e.g. make testacc-tofu SUITE='^TestAccProject_'
SUITE?=TestAcc
testacc-tofu: fmtcheck
	TF_ACC=1 \
	TF_ACC_TERRAFORM_PATH=$$(command -v tofu) \
	TF_ACC_PROVIDER_HOST=registry.opentofu.org \
	TF_ACC_PROVIDER_NAMESPACE=hashicorp \
	go test -tags internal ./cbws/ -run '$(SUITE)' -v $(TESTARGS) -timeout 120m

docs:
	@sh -c "'$(CURDIR)/scripts/gen-docs.sh'"

vet:
	@echo "go vet ."
	@go vet $$(go list ./... | grep -v vendor/) ; if [ $$? -eq 1 ]; then \
		echo ""; \
		echo "Vet found suspicious constructs. Please check the reported constructs"; \
		echo "and fix them if necessary before submitting the code for review."; \
		exit 1; \
	fi

fmt:
	gofmt -w $(GOFMT_FILES)

fmtcheck:
	@sh -c "'$(CURDIR)/scripts/gofmtcheck.sh'"

errcheck:
	@sh -c "'$(CURDIR)/scripts/errcheck.sh'"

test-compile:
	@if [ "$(TEST)" = "./..." ]; then \
		echo "ERROR: Set TEST to a specific package. For example,"; \
		echo "  make test-compile TEST=./$(PKG_NAME)"; \
		exit 1; \
	fi
	go test -c $(TEST) $(TESTARGS)

website:
ifeq (,$(wildcard $(GOPATH)/src/$(WEBSITE_REPO)))
	echo "$(WEBSITE_REPO) not found in your GOPATH (necessary for layouts and assets), get-ting..."
	git clone https://$(WEBSITE_REPO) $(GOPATH)/src/$(WEBSITE_REPO)
endif
	@$(MAKE) -C $(GOPATH)/src/$(WEBSITE_REPO) website-provider PROVIDER_PATH=$(shell pwd) PROVIDER_NAME=$(PKG_NAME)

website-test:
ifeq (,$(wildcard $(GOPATH)/src/$(WEBSITE_REPO)))
	echo "$(WEBSITE_REPO) not found in your GOPATH (necessary for layouts and assets), get-ting..."
	git clone https://$(WEBSITE_REPO) $(GOPATH)/src/$(WEBSITE_REPO)
endif
	@$(MAKE) -C $(GOPATH)/src/$(WEBSITE_REPO) website-provider-test PROVIDER_PATH=$(shell pwd) PROVIDER_NAME=$(PKG_NAME)

.PHONY: build build-internal test testacc testacc-tofu docs vet fmt fmtcheck errcheck test-compile website website-test
