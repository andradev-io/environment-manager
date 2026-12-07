VERSION=dev
COMMIT=$(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS=-X 'github.com/andradev-io/environment-manager/internal/buildinfo.Version=$(VERSION)' -X 'github.com/andradev-io/environment-manager/internal/buildinfo.Commit=$(COMMIT)'
BINARY_NAME=envmgr
OUTPUT_DIR=.bin
ifeq ($(OS),Windows_NT)
    RM = if exist "$(OUTPUT_DIR)" rmdir /s /q "$(OUTPUT_DIR)"
else
    RM = if [ -d "$(OUTPUT_DIR)" ]; then rm -rf "$(OUTPUT_DIR)"; fi
endif
.PHONY: clean build build_linux build_windows build_darwin build_freebsd clean_all build_all panel
clean:
	@$(RM)
build:
	@echo "Building version: $(VERSION)"
	go build -o $(OUTPUT_DIR)/$(GOARCH)/$(GOOS)/$(BINARY_NAME) --ldflags="$(LDFLAGS)" main.go
build_linux:
	@$(MAKE) build GOOS=linux GOARCH=386
	@$(MAKE) build GOOS=linux GOARCH=amd64
build_windows:
	@$(MAKE) build GOOS=windows GOARCH=386 BINARY_NAME=$(BINARY_NAME).exe
	@$(MAKE) build GOOS=windows GOARCH=amd64 BINARY_NAME=$(BINARY_NAME).exe
build_darwin:
	@$(MAKE) build GOOS=darwin GOARCH=amd64
build_freebsd:
	@$(MAKE) build GOOS=freebsd GOARCH=386
	@$(MAKE) build GOOS=freebsd GOARCH=amd64
clean_all:
	@if [ -d "$(OUTPUT_DIR)" ]; then rm -rf $(OUTPUT_DIR); fi
build_all: clean build_linux build_windows build_darwin build_freebsd

# Build the admin panel SPA and copy it into internal/web/dist so the Go
# binary embeds the real UI. Without this target a plain `go build` embeds
# the committed placeholder index.html.
panel:
	cd panel && npm ci && npm run build
	rm -rf internal/web/dist
	mkdir -p internal/web/dist
	cp -r panel/dist/. internal/web/dist/

