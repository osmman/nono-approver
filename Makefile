APP := build/Nono Approver.app/Contents
UI_TEST_APP := build/Nono Approver UI Tests.app
UI_TEST_BIN := $(UI_TEST_APP)/Contents/MacOS/nono-ui-test

.PHONY: app test e2e ui-test-app test-ui test-ui-manual test-ui-banner
app:
	mkdir -p "$(APP)/MacOS"
	go build -trimpath -o "$(APP)/MacOS/nono-approver" .
	go build -trimpath -o "$(APP)/MacOS/nono-commit-signer" ./cmd/nono-commit-signer
	codesign --force --sign - "$(APP)/MacOS/nono-commit-signer"
	cp Info.plist "$(APP)/Info.plist"
	codesign --force --sign - "build/Nono Approver.app"

ui-test-app:
	mkdir -p "$(UI_TEST_APP)/Contents/MacOS"
	go build -tags uitest -trimpath -o "$(UI_TEST_BIN)" ./e2e/uitest
	cp e2e/uitest/Info.plist "$(UI_TEST_APP)/Contents/Info.plist"
	codesign --force --sign - "$(UI_TEST_APP)"
	codesign --verify --strict "$(UI_TEST_APP)"

test-ui: ui-test-app
	"$(UI_TEST_BIN)" --self-test

test-ui-manual: ui-test-app
	open "$(UI_TEST_APP)"

test-ui-banner: ui-test-app
	"$(UI_TEST_BIN)" --test-banner

test:
	go test -race ./...

# Real nono against the app's webhook; run outside nono, needs internet.
e2e:
	go test -tags e2e -count=1 -timeout 5m -v ./e2e
