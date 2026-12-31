# Project instructions

- Use English Conventional Commits and open pull requests against main.
- Use Go and GORM for persistence. Avoid raw SQL, including in migrations and tests.
- Build the gateway with `go build ./cmd/gateway`; release-only scripts are in `.github/scripts/`.
- Use GoMock and Gomega. Run gofmt, go vet, golangci-lint v2.12.2 and race tests (`go test -count=1 -race -coverpkg=./... ./...`). Keep statement coverage above 90% across production Go packages.
- Update docs/api.md in English when the protocol changes.
- Use synthetic fixtures and local fakes. Do not send live mail or commit credentials.
