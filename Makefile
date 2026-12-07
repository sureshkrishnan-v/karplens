BINARY := karplens
VERSION ?= v1.0.0
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test lint vet clean demo

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/karplens

test:
	go test -race -count=2 -cover ./...

vet:
	go vet ./...

lint:
	golangci-lint run ./...

demo: build
	./bin/$(BINARY) why --demo ip-10-0-1-101.ec2.internal
	@echo ""
	./bin/$(BINARY) why --demo ip-10-0-1-102.ec2.internal
	@echo ""
	./bin/$(BINARY) pending --demo

clean:
	rm -rf bin/
