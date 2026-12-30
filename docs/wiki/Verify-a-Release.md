<img src="images/security.png" alt="Security. What ProdCaptain protects, and what it leaves to you." width="880">

# Verify a Release

[Home](Home.md) › Security

Check a release once by hand, the first time you install ProdCaptain. After that, `prodcaptain update` does it for you.

## What is signed

A release is a GitHub release of `lbardelli/prodcaptain` with four files:

| File | What it is |
| --- | --- |
| `prodcaptain-<tag>-darwin-arm64.tar.gz` | The program |
| `checksums.txt` | The program's checksum |
| `checksums.txt.sig` | The release key's signature of `checksums.txt` |
| `acceptance-report.json` | The record of the test runs made with exactly this program |

A beta (`vX.Y.Z-beta.N`) or a test release (`vX.Y.Z-test.N`) is a pre-release, signed the same way, without `acceptance-report.json`: release acceptance hasn't run on it.

The signature covers the checksums, and the checksums cover the program. The VS Code extension is inside the program, so one signature covers both.

## Why check at all

GitHub also checks each release after it is published, and every week the latest full release, or the newest beta while there is none, with the repository's **Verify release** workflow. That is a second check, not a replacement for yours.

Anyone who can publish in the repository, or change a download on its way, could replace the program. The signature shows that it was made with the release key. It doesn't show that the program is free of defects.

## The first install

Nothing on your Mac can check it for you yet. The commands are in [Install a release](Install-and-Update.md#install-a-release). In short:

1. Download the release's files with `gh`.
2. Verify the signature of `checksums.txt` with `ssh-keygen`.
3. **Compare the key's fingerprint** with the one the [user guide](../user-guide.md#installing-from-a-release) lists for your release.
4. Verify the program's checksum.
5. Only then move it into place.

Step 3 is the one people skip. Without it, the signature only shows that *some* key signed the file.

If any step gives another result, stop, install nothing, and tell the maintainer.

The fingerprint is deliberately not on this page. It belongs in one reviewed place.

## Later updates

`prodcaptain update` performs these checks with the key built into the program you already verified. If one fails, it refuses with `update_refused` and changes nothing.

It keeps the previous program as `prodcaptain.prev`. To go back:

```sh
mv ~/.local/bin/prodcaptain.prev ~/.local/bin/prodcaptain
```

## The agent tools

`prodcaptain install-cli` checks Claude Code and Codex in a similar way: a build is installed only when its checksum equals both the one fixed in ProdCaptain and the one the vendor publishes.

## Limits

- The program isn't notarized by Apple. macOS blocks a copy downloaded with a browser, until you remove its mark as [Install and Update](Install-and-Update.md#install-a-release) shows.
- VS Code doesn't check the extension's signature. Install it only with `prodcaptain extension install` from a verified program.
- The signature is only as safe as the maintainer's key.

## Next

[Install and Update](Install-and-Update.md).
