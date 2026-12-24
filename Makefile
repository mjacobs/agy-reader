# Keep local Go experiments under tmp/ out of the reader's checks.
PKGS := . ./cmd/... ./internal/...
BIN := bin/agy-reader
CMD := ./cmd/agy-reader
MCP_BIN := bin/agy-reader-mcp
MCP_CMD := ./cmd/agy-reader-mcp
PREFIX ?= /usr/local
PYTHON ?= python3
GOFILES := $(shell find . -maxdepth 1 -name '*.go') $(shell find internal cmd -name '*.go')

# Release archives (`make dist`). VERSION is the tag being released; a build
# outside a tag gets git's description of the checkout.
VERSION ?= $(shell git describe --tags --always --dirty)
DIST_PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
VERSION_PKG := github.com/mjacobs/agy-reader/internal/cli

# Make would expand a "$" in a VERSION given on the command line or in the
# environment before the dist recipe could reject it, and build under the
# shortened name. Refuse it here, on the value as it was given.
ifneq (,$(findstring command,$(origin VERSION))$(findstring environment,$(origin VERSION)))
ifneq (,$(findstring $$,$(value VERSION)))
$(error VERSION must not contain a dollar sign)
endif
endif

.PHONY: fmt vet lint test validate maintenance-test verify-snapshots race build dist shim check clean install install-skills

fmt:
	gofmt -w $(GOFILES)

vet:
	go vet $(PKGS)

lint:
	golangci-lint run $(PKGS)

test:
	go test $(PKGS)

validate:
	@cache=$$(mktemp -d); \
	trap 'rm -rf "$${cache:?}"' EXIT; \
	gocache=$$(go env GOCACHE); \
	gomodcache=$$(go env GOMODCACHE); \
	gopath=$$(go env GOPATH); \
	HOME=/nonexistent XDG_CONFIG_HOME=/nonexistent XDG_CACHE_HOME="$$cache" \
		ANTIGRAVITY_DAEMON_URL= ANTIGRAVITY_CSRF_TOKEN= ANTIGRAVITY_CLI_ROOT= \
		GOCACHE="$$gocache" GOMODCACHE="$$gomodcache" GOPATH="$$gopath" \
		go test -race -count=1 ./internal/validation/... ./cmd/agy-reader-mcp/...
	$(PYTHON) -B -m unittest scripts/test_capture_public_corpus.py -v

maintenance-test:
	@$(PYTHON) -B -c 'from google.protobuf import descriptor_pb2' || { \
		echo "maintenance-test requires Python protobuf. Set PYTHON to the interpreter with the maintenance dependencies (see docs/completeness.md)." >&2; \
		exit 1; \
	}
	$(PYTHON) -B -m unittest discover -s scripts -p 'test_*.py' -v

# Recheck every saved schema snapshot offline: checksums, no missing or extra
# files, and the combined schema rebuilt from the individual records.
verify-snapshots:
	$(PYTHON) -B scripts/agy_proto_snapshot.py verify-all

race:
	go test -race $(PKGS)

build:
	go build -o $(BIN) $(CMD)
	go build -o $(MCP_BIN) $(MCP_CMD)

# Cross-compile one archive per platform into dist/, plus checksums.txt listing
# exactly the archives this run built. Neither program has cgo, so every target
# builds from any host. Each archive holds, at its top level, agy-reader,
# agy-reader-mcp, LICENSE, and THIRD_PARTY_LICENSES.txt with the notices of the
# Go standard library and the modules compiled into either of that platform's
# binaries. The README is left out because its links point at files only the
# repository has. The unpacked files stay under dist/bin/ for inspection.
dist:
	@case "$(VERSION)" in \
		""|*[!A-Za-z0-9._+-]*) \
			echo "make dist: VERSION '$(VERSION)' may contain only letters, digits and . _ + -; pass VERSION=..." >&2; \
			exit 1;; \
	esac
	@set -e; archives=""; for platform in $(DIST_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		name="agy-reader_$(VERSION)_$${os}_$${arch}"; \
		echo "building $$name.tar.gz"; \
		mkdir -p "dist/bin/$${os}_$${arch}"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w -X $(VERSION_PKG).version=$(VERSION)" \
			-o "dist/bin/$${os}_$${arch}/" $(CMD) $(MCP_CMD); \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch scripts/third-party-licenses.sh $(CMD) $(MCP_CMD) \
			> "dist/bin/$${os}_$${arch}/THIRD_PARTY_LICENSES.txt"; \
		tar -czf "dist/$$name.tar.gz" \
			-C "dist/bin/$${os}_$${arch}" agy-reader agy-reader-mcp THIRD_PARTY_LICENSES.txt \
			-C "$(CURDIR)" LICENSE; \
		archives="$$archives $$name.tar.gz"; \
	done; \
	cd dist; \
	if command -v sha256sum >/dev/null 2>&1; then \
		sha256sum $$archives > checksums.txt; \
	else \
		shasum -a 256 $$archives > checksums.txt; \
	fi; \
	cat checksums.txt

# Opt-in preload library for `scripts/agy-pair.py --token-mode=shim`.
# Needs a C compiler; Linux and glibc only. Never built by default.
shim:
	install -d bin
	$(CC) -shared -fPIC -O2 -Wall -Wextra -o bin/agy-pair-shim.so scripts/agy-pair-shim.c

install: build
	install -d "$(PREFIX)/bin"
	install -m 755 "$(BIN)" "$(PREFIX)/bin/agy-reader"
	install -m 755 "$(MCP_BIN)" "$(PREFIX)/bin/agy-reader-mcp"

check: fmt vet lint test validate maintenance-test build

clean:
	rm -rf bin dist

# Install first-party skills (tracked under skills/) into the agent skill dirs
# as relative symlinks. Those dirs (.claude/skills, .agents/skills) are
# gitignored install targets; skills/ is the source of truth. Idempotent.
install-skills:
	@for d in skills/*/; do \
		name=$$(basename "$$d"); \
		for agent in .claude .agents; do \
			mkdir -p "$$agent/skills"; \
			ln -sfn "../../skills/$$name" "$$agent/skills/$$name"; \
			echo "linked $$agent/skills/$$name -> ../../skills/$$name"; \
		done; \
	done
