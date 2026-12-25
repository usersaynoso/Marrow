VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo 0.1.0-dev)
# The client ID of Marrow's own Trakt app, from the environment. Empty is fine:
# the build then has no Trakt (docs/development.md). The shell fills it in, so
# make never prints it.
TRAKT_CLIENT_ID ?=
export TRAKT_CLIENT_ID
LDFLAGS := -s -w -X github.com/usersaynoso/marrow/internal/config.Version=$(VERSION) -X github.com/usersaynoso/marrow/internal/config.TraktClientID=$$TRAKT_CLIENT_ID
PLATFORMS ?= linux/amd64 linux/arm64 linux/arm darwin/amd64 darwin/arm64 windows/amd64
IMAGE ?= ghcr.io/usersaynoso/marrow
ARCH ?= amd64

.PHONY: all web build test race e2e check run dist installer mac-app package docker clean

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
# The Windows programs are the desktop app: no console window, an icon in the
# file, and data in the user's own folder (see internal/config.Mode). The icon
# is compiled in from a .syso file that go-winres writes next to main.go (git
# ignores it, and only Windows builds read it). The Mac binaries built here
# have no menu bar icon, because that needs a Mac to build; the real Mac app
# comes from "make mac-app".
DESKTOP := -X github.com/usersaynoso/marrow/internal/config.Mode=desktop
WINRES := github.com/tc-hib/go-winres@v0.3.3
NUMVER := $(or $(shell echo "$(VERSION)" | sed -n 's/^v\{0,1\}\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\).*/\1/p'),0.1.0)

dist:
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; extra=; gui=; \
		if [ $$os = windows ]; then \
			ext=.exe; extra="$(DESKTOP)"; gui="-H windowsgui"; \
			go run $(WINRES) simply --arch $$arch --out cmd/marrow/rsrc --icon deploy/packaging/icons/marrow.ico --manifest gui \
				--product-name Marrow --file-description Marrow --original-filename marrow.exe \
				--product-version $(NUMVER) --file-version $(NUMVER) || exit 1; \
		fi; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS) $$extra $$gui" -o dist/$$os-$$arch/marrow$$ext ./cmd/marrow || exit 1; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS) $$extra" -o dist/$$os-$$arch/marrowctl$$ext ./cmd/marrowctl || exit 1; \
	done

# The Windows installer, dist/windows-amd64/Marrow-Setup.exe. Needs NSIS
# (makensis) and "make dist".
installer:
	makensis -V2 -DVERSION=$(NUMVER) -DSRC=$(CURDIR)/dist/windows-amd64 -DOUT=$(CURDIR)/dist/windows-amd64/Marrow-Setup.exe deploy/packaging/windows/installer.nsi

# The Mac app, as two disk images in dist/. Only works on a Mac. Run "make web" first.
mac-app:
	deploy/packaging/macos/build-app.sh $(VERSION)

# deb, rpm and apk packages in dist/. Needs nfpm and "make dist". nfpm fills
# in $${ARCH} for "arch:" but not inside file paths, so sed does those.
package:
	@sed 's|linux-$${ARCH}|linux-$(ARCH)|g' deploy/packaging/nfpm.yaml > dist/nfpm-$(ARCH).yaml
	@for f in deb rpm apk; do \
		VERSION=$(patsubst v%,%,$(VERSION)) ARCH=$(ARCH) nfpm package --config dist/nfpm-$(ARCH).yaml --packager $$f --target dist/ || exit 1; \
	done

# A multi-architecture image. Add PUSH=1 to push it.
docker:
	docker buildx build -f deploy/Dockerfile --platform linux/amd64,linux/arm64 --build-arg VERSION=$(VERSION) --build-arg TRAKT_CLIENT_ID -t $(IMAGE):$(VERSION) $(if $(PUSH),--push,) .

clean:
	rm -rf bin dist web/dist/assets web/test-results web/playwright-report
