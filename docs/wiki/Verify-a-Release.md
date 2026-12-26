# Verify a Release

[Home](Home.md) › Security

> [!IMPORTANT]
> **Not available yet.** No release of ProdCaptain has been published. Until v1.0.0 you build from source, and what you trust is the repository you cloned. This page explains the checks a release will need, so that you know them before the first one.

## What is signed

A release will be a private GitHub release with the program, a `checksums.txt` file and its signature. The signature covers the checksums, and the checksums cover the program. The VS Code extension is inside the program, so one signature covers both.

## Why check at all

Anyone who can publish in the repository, or change a download on its way, could replace the program. The signature shows that it was made with the release key. It doesn't show that the program is free of defects.

## The first install

Nothing on your Mac can check it for you yet, so you will do it yourself:

1. Download the release's files with `gh`.
2. Verify the signature of `checksums.txt` with `ssh-keygen`.
3. **Compare the key's fingerprint** with the one in the repository's [user guide](../user-guide.md#repository-settings). Until the first release is published, no fingerprint is listed there.
4. Verify the program's checksum.
5. Only then move it into place.

If any step gives another result, stop, install nothing, and tell the maintainer.

The fingerprint is deliberately not on this page. It belongs in one reviewed place.

## Later updates

`prodcaptain update` performs these checks with the key built into the program you already verified. If one fails, it refuses with `update_refused` and changes nothing.

It keeps the previous program as `prodcaptain.prev`. To go back:

```sh
mv ~/.local/bin/prodcaptain.prev ~/.local/bin/prodcaptain
```

## The agent tools

`prodcaptain install-cli` checks Claude Code and Codex in a similar way today: a build is installed only when its checksum equals both the one fixed in ProdCaptain and the one the vendor publishes.

## Limits

- The program isn't notarized by Apple. macOS blocks a copy downloaded with a browser.
- VS Code doesn't check the extension's signature. Install it only with `prodcaptain extension install` from a verified program.
- The signature is only as safe as the maintainer's key.

## Next

[Install and Update](Install-and-Update.md).
