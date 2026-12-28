# Security policy

## Report a vulnerability

Report it privately: open the repository's [Security tab](https://github.com/lbardelli/prodcaptain/security/advisories/new) and choose **Report a vulnerability**. Don't open a public issue or pull request for it.

Say which version you use (`prodcaptain version`), what an attacker can do, and the steps that show it. Leave out credentials and private code.

ProdCaptain is maintained by one person, so support is best effort, with no promised response time.

## Supported versions

Only the latest release gets security fixes. Install it with `prodcaptain update`.

## Known limits

The [security model](docs/wiki/Security-Model.md) says what ProdCaptain protects and what it leaves to you. In particular, agents that edit code run under your macOS account and can read your credentials. That is a documented limit, not a new report.

## Check a release

Each release is signed. [Verify a Release](docs/wiki/Verify-a-Release.md) shows how to check it before you install it.
