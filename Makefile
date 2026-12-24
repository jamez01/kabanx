.PHONY: test vet build-linux build-macos build-windows clean

BINARY := kabanx

test:
	go test -v ./...

vet:
	go vet ./...
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./internal/...
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./internal/...

build-linux:
	go build -tags "desktop,production,webkit2_41" -o $(BINARY) .

build-macos:
	wails build -platform darwin/universal

build-windows:
	wails build -platform windows/amd64

clean:
	rm -f $(BINARY) $(BINARY).exe
	rm -rf build/bin
