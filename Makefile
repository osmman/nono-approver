APP := build/Nono Approver.app/Contents

.PHONY: app test e2e
app:
	mkdir -p "$(APP)/MacOS"
	go build -trimpath -o "$(APP)/MacOS/nono-approver" .
	go build -trimpath -o "$(APP)/MacOS/nono-commit-signer" ./cmd/nono-commit-signer
	codesign --force --sign - "$(APP)/MacOS/nono-commit-signer"
	cp Info.plist "$(APP)/Info.plist"
	codesign --force --sign - "build/Nono Approver.app"

test:
	go test -race ./...

# Real nono against the app's webhook; run outside nono, needs internet.
e2e:
	go test -tags e2e -count=1 -timeout 5m -v ./e2e
