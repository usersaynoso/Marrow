VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo 0.1.0-dev)
LDFLAGS := -s -w -X github.com/usersaynoso/marrow/internal/config.Version=$(VERSION)
PLATFORMS ?= linux/amd64 linux/arm64 linux/arm darwin/amd64 darwin/arm64 windows/amd64
IMAGE ?= ghcr.io/usersaynoso/marrow
ARCH ?= amd64

.PHONY: all web build test race e2e check run dist package docker clean

all: web build

web:
	cd web && npm ci && npm run build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/marrow ./cmd/marrow
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/marrowctl ./cmd/marrowctl

test:
	go vet ./...
	go test ./...

race:
	go test -race ./...

# Needs the binary (make all) and a browser (cd web && npx playwright install chromium).
e2e:
	cd web && npx playwright test

# Everything CI runs.
check: test race web build e2e

run: build
	MARROW_DATA_DIR=./data ./bin/marrow

# Binaries for every supported platform, in dist/<os>-<arch>/. Run "make web" first.
dist:
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$$os-$$arch/marrow$$ext ./cmd/marrow || exit 1; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$$os-$$arch/marrowctl$$ext ./cmd/marrowctl || exit 1; \
	done

# deb, rpm and apk packages in dist/. Needs nfpm and "make dist". nfpm fills
# in $${ARCH} for "arch:" but not inside file paths, so sed does those.
package:
	@sed 's|linux-$${ARCH}|linux-$(ARCH)|g' deploy/packaging/nfpm.yaml > dist/nfpm-$(ARCH).yaml
	@for f in deb rpm apk; do \
		VERSION=$(patsubst v%,%,$(VERSION)) ARCH=$(ARCH) nfpm package --config dist/nfpm-$(ARCH).yaml --packager $$f --target dist/ || exit 1; \
	done

# A multi-architecture image. Add PUSH=1 to push it.
docker:
	docker buildx build -f deploy/Dockerfile --platform linux/amd64,linux/arm64 --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) $(if $(PUSH),--push,) .

clean:
	rm -rf bin dist web/dist/assets web/test-results web/playwright-report
