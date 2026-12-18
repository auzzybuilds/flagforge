GO ?= go
ADDR ?= :8080
DATA ?= ./data.json

.PHONY: build run demo test bench load fmt vet docker clean

build:
	$(GO) build -o bin/flagforge ./cmd/flagforge
	$(GO) build -o bin/flagbench ./cmd/flagbench

run:
	$(GO) run ./cmd/flagforge serve --addr $(ADDR) --data $(DATA)

demo:
	./scripts/demo.sh

test:
	$(GO) test -race -count=1 ./...

bench:
	$(GO) test -run '^$$' -bench . -benchmem ./internal/eval

load:
	$(GO) run ./cmd/flagbench -url http://127.0.0.1:8099 -flag demo-checkout

fmt:
	gofmt -l .

vet:
	$(GO) vet ./...

docker:
	docker build -t flagforge:local .
	docker compose config --quiet

clean:
	rm -rf bin coverage.out
