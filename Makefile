.PHONY: build linux test
build:
	go build -trimpath -o bin/hgweb ./cmd/hgweb
linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/hgweb-linux-amd64 ./cmd/hgweb
test:
	go test -race ./...
	go vet ./...
	python3 -m unittest discover -s scripts
