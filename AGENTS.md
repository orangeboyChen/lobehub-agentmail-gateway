# Project instructions

- Use English Conventional Commits and open pull requests against main.
- Use Go and GORM for persistence. Avoid raw SQL, including in migrations and tests.
- Use GoMock and Gomega. Run gofmt, go vet and race tests. Keep statement coverage above 90% across production Go packages.
- Update docs/api.md in English when the protocol changes.
- Use synthetic fixtures and local fakes. Do not send live mail or commit credentials.
