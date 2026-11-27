APP := build/Nono Approver.app/Contents

.PHONY: app test
app:
	mkdir -p "$(APP)/MacOS"
	go build -trimpath -o "$(APP)/MacOS/nono-approver" .
	cp Info.plist "$(APP)/Info.plist"
	codesign --force --sign - "build/Nono Approver.app"

test:
	go test -race ./...
