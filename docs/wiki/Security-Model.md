# Security Model

[Home](Home.md) › Security

ProdCaptain reduces the harm an AI agent, or code it writes, can do by accident. It does this in four separate places. A strong protection in one says nothing about the others.

```mermaid
flowchart LR
  subgraph you["Your account on your Mac"]
    oldfactory["prodcaptain<br/>runs as you"]
    ro["Read-only agents<br/>reading tools only,<br/>known credential paths denied"]
    ed["Editing agents<br/>run as you, writes limited<br/>by the agent tool"]
    subgraph box["macOS sandbox"]
      ch["Checks<br/>project folder only,<br/>no network by default"]
    end
    cred[("Sign-ins, keychain,<br/>SSH keys")]
    repo[("Project checkout")]
  end
  gh["GitHub"]
  rel["Signed release"]

  oldfactory --> ro
  oldfactory --> ed
  oldfactory --> ch
  ro -->|"read"| repo
  ed -->|"read and write"| repo
  ch -->|"read and write,<br/>not .git"| repo
  ro -. "denied" .-x cred
  ch -. "denied" .-x cred
  ed -. "not blocked<br/>by ProdCaptain" .-> cred
  oldfactory -->|"commit, push, issues"| gh
  rel -->|"verified before update"| oldfactory
```

| Area | What it protects | How | What it doesn't do |
| --- | --- | --- | --- |
| **Repository** | Your branches and history | Only ProdCaptain's steps write to git and GitHub, after the checks and the secret scan. Agent steps that move git fail | It can't stop someone with push access from pushing. GitHub Free doesn't protect private branches |
| **Agents** | The project, and your credentials | Read-only roles get reading tools and are denied known credential paths. GitHub tokens are removed from the environment | **Editing agents aren't isolated from the rest of your account.** See [Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md) |
| **Checks** | Your Mac, from code an agent just wrote | macOS sandbox: project folder only, no credentials, no network by default | A check with `network: true` can send out what it can read. See [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) |
| **Releases** | The ProdCaptain program itself | Signature and checksum verified before an update | **Not available yet.** See [Verify a Release](Verify-a-Release.md) |

## Your part

- **Keep valuable credentials off this Mac**, or use a separate macOS user for ProdCaptain, if a leak would be serious.
- **Give `gh` only the access it needs.** ProdCaptain acts with that account's rights.
- **Review the pull requests**, above all changed dependencies, scripts and settings.
- **Protect the base branch** on GitHub where your plan allows it.
- **Treat outside text as untrusted.** An issue or a comment written by a stranger is read by an agent, and can contain instructions meant for it.

> [!WARNING]
> ProdCaptain makes unsafe actions harder and easier to notice. It doesn't make it safe to run agents on untrusted code or instructions, and it isn't a replacement for a security review.

## Next

[Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md).
