.PHONY: check gate build vet lint cli-docs test-short test dist

# check is the commit stage, run before every land and by ci.yml. -short leaves
# out only the comparison with an installed Codex, which needs one exact version.
check: build vet lint cli-docs test-short

# gate is the full suite. full.yml runs it on Linux and macOS, on a release
# candidate and at night, and beside it what Windows can run.
gate: build vet lint cli-docs test

build:
	go build -o dist/skills-switch ./cmd/skills-switch

vet:
	go vet ./...

# The linter and the Go release it is built with are pinned, so every machine
# reports the same issues. .golangci.yml also makes it check the format. A key
# it does not know it ignores, so config verify (needs the network) comes first.
GOLANGCI_LINT = GOTOOLCHAIN="go$$(go list -m -f '{{.GoVersion}}')" go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.6.2
lint:
	$(GOLANGCI_LINT) config verify
	$(GOLANGCI_LINT) run

# cli-docs compares docs/cli with what the commands say now and changes nothing.
cli-docs:
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && go run ./cmd/gendoc -out "$$tmp" && \
	  { diff -r docs/cli "$$tmp" || { echo "docs/cli is stale: rm -rf docs/cli && go run ./cmd/gendoc" >&2; exit 1; }; }

test-short:
	scripts/test.sh -short -race ./...

test:
	scripts/test.sh -race ./...

# dist builds what a release publishes, with goreleaser v2.17.0 on PATH:
# make dist VERSION=vX.Y.Z. The tag need not exist. est7/homebrew-tap reads
# checksums.txt, which says the same as SHA256SUMS.
dist:
	@test -n "$(VERSION)" || { echo "usage: make dist VERSION=vX.Y.Z" >&2; exit 2; }
	GORELEASER_CURRENT_TAG="$(VERSION)" goreleaser release --clean --skip=publish,validate,announce
	cp dist/SHA256SUMS dist/checksums.txt
