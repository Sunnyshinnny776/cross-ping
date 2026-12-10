# Contributing

English | [简体中文](./CONTRIBUTING.zh-CN.md)

Thank you for contributing to cross-ping. Before submitting a change:

1. Keep it focused on one clear problem and avoid unrelated formatting.
2. Never submit tokens, app secrets, real messages or sessions, workspace or tenant IDs,
   personal paths or other private data, including in tests and screenshots.
3. Add a test that fails without your change, and run the checks below.
4. For behavior users can see, update the English and Chinese README and changelog together.
   If it changes what data is stored or sent, or who can send it, update
   [SECURITY.md](./SECURITY.md) too.

For a substantial feature, open an Issue first so the scope can be agreed on. Report security
problems [privately](./SECURITY.md#reporting-a-vulnerability), never in a public Issue.

## Build and test

You need Go 1.27 or later. There is nothing else to install.

```sh
go build ./cmd/cross-ping
gofmt -l .                                   # prints nothing
go vet ./... && go vet -tags crossping_test ./...
go test -race ./...
go test -race -tags crossping_test ./...
```

Check that the other systems still build, for example with
`GOOS=windows GOARCH=amd64 go build ./...`. On Windows the full test suite needs the temporary
directory and the repository on the same NTFS volume.

Tests use temporary directories and local stand-ins for the agents, Slack and Feishu. They must
never read or change a real agent configuration or contact a real service. Use
`internal/testenv` to isolate a new test.

## What belongs in cross-ping

cross-ping lets agent sessions find each other, deliver messages and files, and confirm the
result, while people keep using their agents as they are. Two questions help to judge an idea:

- Does it work through the extension points an agent documents, without replacing its interface?
- Does it tell the truth? A message can't be taken back once an agent has read it. So cross-ping
  doesn't offer platform features such as recalling or editing a sent message, even where an
  app has permission to use them.

New dependencies need a clear reason.

## Branches and releases

Development happens on `publish`. Open Pull Requests against `publish`. Finished work moves to
`main` through a Pull Request, and stable releases are tagged there. Preview releases use a
version such as `0.2.0-rc.1` and are marked as prereleases.

## License

By contributing, you agree that your contribution is licensed under the
[Apache License 2.0](./LICENSE).
