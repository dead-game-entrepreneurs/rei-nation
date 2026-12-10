# Contributing

Submit changes through a pull request targeting `main`, filling in the pull
request template. The GitHub Actions `go` and `audit-and-image` checks must
pass against the latest base branch before merging. Run the same checks
locally with the commands in the [README](../README.md#development); format Go
code with `scripts/go fmt ./...`, and follow [AGENTS.md](../AGENTS.md).
Contributor changes require the repository owner's approval (see
[CODEOWNERS](CODEOWNERS)); new commits dismiss previous approvals. Resolve
review conversations, including CodeRabbit's, before merging.

External contributors' workflow runs need maintainer approval before they start.
A workflow approval allows CI to run; it does not approve or merge the code.

The owner also uses pull requests. GitHub does not allow self-approval, so the
owner may explicitly bypass the review requirement for their own pull requests.
The separate CI and pull request requirements still apply. Force pushes and
branch deletion are blocked on the default branch. A merge to `main` deploys to
production automatically, so merge only when a server restart is acceptable.

Keep runtime configuration, credentials, game binaries, captures, and player data
out of commits. Use the private reporting process in [SECURITY.md](SECURITY.md) for
vulnerabilities. Dependabot changes require review and are not merged automatically.
Contributions are accepted under the project's [GPLv3 license](../LICENSE); record
the source and preserve the notice of any code adapted from another project in
[THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
