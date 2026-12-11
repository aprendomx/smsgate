BIN := server/bin
LDFLAGS := -s -w

.PHONY: build release test lint apk package

build:
	go build -o $(BIN)/ ./server/cmd/...

release:
	for t in linux-amd64 linux-arm64 darwin-arm64; do \
		CGO_ENABLED=0 GOOS=$${t%-*} GOARCH=$${t#*-} go build -trimpath -ldflags="$(LDFLAGS)" \
			-o $(BIN)/smsgate-$$t ./server/cmd/smsgate || exit 1; \
	done

# Paquete para el VPS: make package ARCH=arm64
ARCH ?= amd64
package: release
	rm -rf $(BIN)/pkg && mkdir -p $(BIN)/pkg && cp -R deploy $(BIN)/pkg/smsgate
	cp $(BIN)/smsgate-linux-$(ARCH) $(BIN)/pkg/smsgate/smsgate
	COPYFILE_DISABLE=1 tar --no-xattrs -C $(BIN)/pkg -czf $(BIN)/smsgate-$(ARCH).tar.gz smsgate

test:
	go test -race ./...
	cd android && ./gradlew testDebugUnitTest

lint:
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...
	cd android && ./gradlew ktlintCheck lintDebug

apk:
	cd android && ./gradlew assembleDebug
