APP_BUNDLE := build/Nono Approver.app
APP := $(APP_BUNDLE)/Contents
UI_TEST_APP := build/Nono Approver UI Tests.app
UI_TEST_BIN := $(UI_TEST_APP)/Contents/MacOS/nono-ui-test
PACK_DIR ?= ../nono-packs/nono-approver

export VERSION BUILD_NUMBER

.PHONY: app app-bundle dist dist-check test e2e test-push test-commit test-pack ui-test-app test-ui test-ui-manual test-ui-banner
app: app-bundle
	codesign --force --sign - "$(APP)/MacOS/nono-commit-signer"
	codesign --force --sign - "$(APP_BUNDLE)"

app-bundle:
	mkdir -p "$(APP)/MacOS" "$(APP)/Resources/push-transport/refs" "$(APP)/Resources/push-transport/objects"
	printf 'ref: refs/heads/unused\n' > "$(APP)/Resources/push-transport/HEAD"
	go build -trimpath -o "$(APP)/MacOS/nono-approver" .
	go build -trimpath -o "$(APP)/MacOS/nono-commit-signer" ./cmd/nono-commit-signer
	cp Info.plist "$(APP)/Info.plist"
	cp assets/AppIcon.icns "$(APP)/Resources/AppIcon.icns"

dist dist-check:
	@/bin/sh scripts/dist.sh $@ "$(MAKE)"

ui-test-app:
	mkdir -p "$(UI_TEST_APP)/Contents/MacOS"
	go build -tags uitest -trimpath -o "$(UI_TEST_BIN)" ./e2e/uitest
	cp e2e/uitest/Info.plist "$(UI_TEST_APP)/Contents/Info.plist"
	codesign --force --sign - "$(UI_TEST_APP)"
	codesign --verify --strict "$(UI_TEST_APP)"

test-ui: ui-test-app
	@set -e; output=$$(mktemp -d "$(CURDIR)/build/ui-test.XXXXXXXX"); \
	trap 'rm -rf "$$output"' EXIT; \
	open -n -W --stdout "$$output/stdout" --stderr "$$output/stderr" "$(UI_TEST_APP)" --args --self-test; \
	cat "$$output/stdout" "$$output/stderr"; \
	grep -qx 'PASS packaged AppKit review' "$$output/stdout"

test-ui-manual: ui-test-app
	open "$(UI_TEST_APP)"

test-ui-banner: ui-test-app
	"$(UI_TEST_BIN)" --test-banner

test:
	go test -race ./...

# Real nono against the app's webhook; run outside nono, needs internet.
e2e:
	go test -tags e2e -count=1 -timeout 5m -v ./e2e

test-push:
	go test -tags e2e -count=1 -timeout 5m -v ./e2e -run '^TestPushReview'

# Real nono commit review from a sandboxed agent; run outside nono, needs gpg.
test-commit:
	go test -tags e2e -count=1 -timeout 5m -v ./e2e -run '^TestCommitReviewNono'

test-pack:
	nono --version
	NONO_APPROVER_PACK_DIR="$(abspath $(PACK_DIR))" go test -tags e2e -count=1 -timeout 3m -v ./e2e -run '^TestDistribution|^TestSandboxCannotConnect'
