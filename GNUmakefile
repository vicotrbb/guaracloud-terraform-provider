default: fmt lint test generate

install:
	go install .

fmt:
	gofmt -s -w .

lint:
	golangci-lint run

test:
	go test -race ./...

# Creates real resources in the account of GUARA_API_KEY.
testacc:
	TF_ACC=1 go test -v -run '^TestAcc' -timeout 60m ./internal/provider

generate:
	cd tools && go generate ./...

.PHONY: default install fmt lint test testacc generate
