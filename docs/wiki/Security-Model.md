<img src="images/security.png" alt="Security. What ProdCaptain protects, and what it leaves to you." width="880">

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

  classDef work fill:#1257D6,stroke:#1257D6,color:#FFFFFF
  classDef calm fill:#E1ECFF,stroke:#7FA6EA,color:#0C1B33
  style you fill:none,stroke:#7FA6EA
  style box fill:none,stroke:#7FA6EA
  class oldfactory,ro,ed,ch work
  class cred,repo,gh,rel calm
```

**Blue:** ProdCaptain and its agents work. Pale: everything else.

| Area | What it protects | How | What it doesn't do |
| --- | --- | --- | --- |
| **Repository** | Your branches and history | Only ProdCaptain's steps write to git and GitHub, after the checks and the secret scan. Agent steps that move git fail | It can't stop someone with push access from pushing. GitHub can, with a protected branch. In a private repository that needs GitHub Pro or higher |
| **Agents** | The project, and your credentials | Read-only roles get reading tools and are denied known credential paths. GitHub tokens are removed from the environment | **Editing agents aren't isolated from the rest of your account.** See [Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md) |
| **Checks** | Your Mac, from code an agent just wrote | macOS sandbox: project folder only, no credentials, no network by default | A check with `network: true` can send out what it can read. See [Check Sandbox and Secret Scan](Check-Sandbox-and-Secret-Scan.md) |
| **Releases** | The ProdCaptain program itself | Signature and checksum verified before an update | You check the first install yourself. A signature doesn't show that the program is free of defects. See [Verify a Release](Verify-a-Release.md) |

## Your part

- **Keep valuable credentials off this Mac**, or use a separate macOS user for ProdCaptain, if a leak would be serious.
- **Give `gh` only the access it needs.** ProdCaptain acts with that account's rights.
- **Review the pull requests**, above all changed dependencies, scripts and settings.
- **Protect the base branch** on GitHub, so that nobody pushes to it directly or deletes it. For a private repository this needs GitHub Pro, Team or Enterprise. Don't require a status check: ProdCaptain runs its checks on your Mac and reports them in a comment, not as GitHub statuses, so such a rule would block every merge. If you work alone, don't require an approving review either: GitHub doesn't let you approve your own pull request.
- **Treat outside text as untrusted.** An issue or a comment written by a stranger is read by an agent, and can contain instructions meant for it.

> [!WARNING]
> ProdCaptain makes unsafe actions harder and easier to notice. It doesn't make it safe to run agents on untrusted code or instructions, and it isn't a replacement for a security review.

## Next

[Agent and Credential Boundaries](Agent-and-Credential-Boundaries.md).
