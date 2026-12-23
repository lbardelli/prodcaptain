---
name: security-baseline
description: Set a project's security baseline at inception. Learn the project type from up to five short questions, then check for hardcoded secrets, check the repository's visibility, and check the architecture against a short per-type OWASP checklist, and write one Markdown report with numbered SEC-<n> requirements. Use after solution architecture and before the contract documents are written, or with --onboarding for an existing project. Its secret scan is also reused by the development skills. It writes only its report.
version: 1.0.0
capabilities: [read-repo, edit-repo, github-read, interactive]
---

# Security Baseline

Find the security gaps a new project starts with, while they are cheap to fix, and turn them into requirements the contract documents can carry.

## Usage

`/security-baseline [solution-architecture-output] [project-shape-output] [report-path]`

## Project context

If a profile in `~/.factory/projects/*.json` has `worktree` equal to `git rev-parse --show-toplevel`, use its values. In factory mode, the values arrive in the contract block. Otherwise, ask the user for repository, base branch, labels and milestones. Never assume them. Ask only for the values this skill uses. Contract documents are looked up by `context.docs[]` role, never by path.

This skill uses:
- `context.docs[]`: the `brief` role, and the `architecture` role if it exists
- `context.architecture_dir` (default `docs/`), where the report is written
- `github.repo`, when set

Without a profile, ask the user which documents hold the `brief` and `architecture` roles. Record a role nobody names as missing. Never assume a role the profile lacks.

Inputs the operator may also pass: the solution-architecture output and the project-shape output (inside the inception workflow, the `manual-step` names both paths), and the report path.

## Factory Mode

When a `FACTORY CONTRACT` block is present, it runs as an interactive `manual-step`. The block overrides the rest of this skill:

- Take the brief, the architecture, the solution-architecture and project-shape outputs, the report path and the repository from the contract block, its input manifest and its arguments.
- Ask the questions (step 1) and stop on scan hits (step 2) in the session, as natively.
- Run no `git` or `gh` writes.
- **Onboarding.** When the arguments ask for onboarding mode, follow Onboarding mode, with ProdCaptain's secret scan of the base commit:
  - The arguments and the input manifest give the scan file, its exit status and its `scan_sha`. They replace `--scan-output`, `--scan-status` and `--scan-sha`.
  - The input manifest gives the research and the assessment.
  - Record no `security:` approval line: the setup's contracts gate approves the documents that carry the report's requirements.

## Rules

- Write only the report. Edit no other file. The one exception: the operator removes a secret themselves, in the same session, at this skill's request.
- Never print a secret value, and never open a hit's file or line (with Read, `cat`, `sed` or any other tool). Report a hit only as `path:line`. The operator inspects each hit.
- Never invent a design. For a gap, state the requirement in one line.
- Name no project, and never assume a role the profile lacks.

## Onboarding mode

`/security-baseline --onboarding --research <research-path> --report <local_onboarding_dir>/security.md --scan-output <path> --scan-status <n> --scan-sha <base-sha>`

For an existing project, run by `/onboard-project`. All five options are required. The steps below apply, except:

- **Scan (step 2).** The supplied result, taken on a detached checkout of `--scan-sha`, replaces the scan. Never scan the consumer worktree. The gate:
  - Exit 0 with no output is clean.
  - Exit 1 passes only when the output lists every hit and each is resolved as in step 2. A confirmed secret follows the removal and rotation procedure and needs a successful rerun on the corrected, pinned revision. A recurring false positive passes when the report records its location and the operator's reason for the scanned revision.
  - Exit 1 without listed hits, any other status, or an unresolved hit blocks: don't record security approval, and stop.
- Record the scanned base SHA (`scanned_sha` in the report's frontmatter), and each hit's location and resolution, never a value. Ask whether any credential was committed or exposed before. State in the report that the scan covers current files only, not Git history. Refer a known incident to the project's credential response process.
- **Checklist (step 4).** Check the `architecture` role document, with the research in place of the design outputs. Without that document, report it as missing documentation. A control the research found in code but the document doesn't state is `observed`, never `pass`; cite its `path:line`. It gets a requirement like a `gap`, without a severity.
- **Report (step 5).** Write it at `--report`. In place of `## Security requirements` and its numbering from `SEC-1`, reconcile with the existing `## Security` section of the `architecture` role document and write:

  ```md
  ## Security requirements (reconciled)
  ### Preserved
  - SEC-<n>: <unchanged requirement, verbatim>
  ### New
  - SEC-<n>: <requirement, numbered above the highest existing number>
  ### Changed
  - SEC-<n>: <new text> — was: <old text>; references: <known issues, plans or documents that cite it>
  ### Retired
  - SEC-<n>: <old text> — reason: <why>; references: <as above>
  ```

  A list with nothing says `None.` Every existing ID appears in Preserved, Changed or Retired. A retired number is never reused. Put each changed or retired ID, with its references, to the operator for decision.
- **Hand off.** Next: return to `/onboard-project`. After resolving those decisions, the operator records the `security:` approval line with this report's hash in the assessment.

## Workflow

### 1. Ask the questions

First read the `brief` role, the `architecture` role if it exists, and the solution-architecture and project-shape outputs if given. Then ask the questions below one at a time, each as a short multiple choice, with "not sure" always allowed. Skip any question those documents already answer, and say where the answer came from (`path#section`).

| # | Question | Options |
| --- | --- | --- |
| 1 | What are you building? | web app, mobile app, API or backend service, CLI or desktop tool, library or package |
| 2 | Do users sign in? | yes, no |
| 3 | Does it store personal data or take payments? | personal data, payments, both, neither |
| 4 | Is it reachable from the public internet? | yes, no (internal network only), not a service |
| 5 | Should the source code be public (open source)? | yes, no |

- Question 1 allows more than one type (for example a web app with an API). The checklist is then the union.
- "Not sure" is recorded as an open question, and the checks treat it as the riskier answer: all five types for question 1, yes for 2 and 4, both for 3, and no for 5.

### 2. Check 1: hardcoded secrets

Run exactly this command from the worktree root. `prodcaptain secret-scan` is the only source of the patterns; other skills run it as "the secret scan".

```bash
prodcaptain secret-scan
```

- Only exit 0 with no output is a clean scan. Exit 1 means hits. Exit 2 means it ran outside a git repository or a `git` command failed: the scan failed, never treat it as clean. Exit 3 means something is staged: unstage with `git reset -q` (it keeps the files, and also works before the first commit), then rerun.
- A refused or incomplete run, or any other exit, is not a clean scan either: stop and report it. Never replace the command with your own search.
- With exit 1, each line on stdout is a hit: `path:line` for a match and a bare path for a tracked env file (`.env`, `.env.local`; not `.env.example`, `.env.sample` or `.env.template`). The `prodcaptain: … (secret_found)` line on stderr is not a hit.
- Values that start with `$`, `{`, `<` or `(` are references or placeholders and don't match; neither do code expressions such as `process.env.X`.

**Any hit stops the skill.** For each hit on stdout, the operator either removes the secret or calls it a false positive with a one-line reason. To remove one, suggest an environment variable or the platform's secret store, then rerun the scan. A hit in a tracked file is already in git history, so removal is not enough: the operator also rotates the secret, and the report records "rotated". Write the report only when every hit is resolved. Commit a removal only after a clean rerun.

Then record:
- each tracked env file: `gap`, High
- `git check-ignore --no-index -q .env` failing (a `.env` would not be ignored): `gap`, Medium

### 3. Check 2: repository visibility

- **Expected:** `private`, or `public` when question 5 is yes.
- **Actual**, the first that applies:
  1. With an `origin` remote: `gh repo view <repo> --json visibility -q .visibility`, where `<repo>` is `github.repo`, or `<owner>/<name>` from the setup block (the last fenced `json` block of the project-shape output, `repo.owner` and `repo.name`) while `github.repo` is not set. Always name the repository explicitly. If the command fails (network or authentication), Actual is `unverified`: add visibility to "Open questions" and don't fall back to the setup block.
  2. Otherwise, `repo.visibility` from the setup block.
  3. Otherwise, `n/a`: "repository not planned yet".
- **A mismatch is a `gap`.** Public when private is expected is High: fix the setup block before repository setup, or, when `origin` already exists, the repository's visibility before the first push. Private when public is expected is Low.
- When Actual is `unverified`, Result is `unverified`, with no severity and no `SEC-<n>`. The open question asks the operator to check visibility with `gh repo view` before the first push.

### 4. Check 3: architecture checklist

Check each item against the `architecture` role document, or the solution-architecture output when that document doesn't exist yet. An item is `pass` when the document states how it is handled (cite the section), `gap` when it doesn't, and `n/a` when the answers rule it out.

| Item | Applies to | Standard |
| --- | --- | --- |
| Authentication: how users sign in, password storage (a slow hash such as Argon2 or bcrypt), session or token expiry | Q2 yes | OWASP Top 10 A07 |
| Authorization: checked on the server for every request, deny by default | Q2 yes, web, API | OWASP Top 10 A01, API Top 10 API1 |
| Input validation and output encoding: injection and XSS | web, API | OWASP Top 10 A03 |
| Transport: TLS for every network connection | web, API, mobile, Q4 yes | OWASP Top 10 A02 |
| Secrets: where keys live at runtime (env, secret store), never in code or the app bundle | all | OWASP Top 10 A02, MASVS-STORAGE |
| Personal data: what is stored, encrypted at rest, retention | Q3 personal data | OWASP Top 10 A02 |
| Payments: handled by a payment provider, no card data stored | Q3 payments | OWASP Top 10 A04 |
| Rate limiting and resource limits | API, Q4 yes | API Top 10 API4 |
| Local storage on the device: no secrets or tokens in plain storage | mobile | MASVS-STORAGE |
| Dependencies: a lock file and automated update alerts | all | OWASP Top 10 A06 |
| Logging: security events logged, no secrets or personal data in logs | web, API, mobile | OWASP Top 10 A09 |
| Release integrity: signed releases or a protected publish token | CLI, library | OWASP Top 10 A08 |

- The editions are pinned: OWASP Top 10 2021, OWASP API Security Top 10 2023 and MASVS v2. Moving to a newer edition is a later version of this skill.
- A `gap` is High for authentication, authorization, secrets and personal data, and Medium otherwise.
- For a `gap`, state the requirement in one line, for example "Passwords are stored with Argon2id or bcrypt". Don't design the solution.

### 5. Write the report

Write `<architecture_dir>/<YYYY-MM-DD>-security.md`, or the report path given. If the file exists, ask before overwriting it.

```md
---
project_types: [<type>, ...]
answers:
  type: <answer>
  sign_in: <answer>
  data: <answer>
  public_internet: <answer>
  open_source: <answer>
open_high: <number of High gaps in this report>
---

# Security baseline

## Checks

### Hardcoded secrets
| Finding | Result | Severity | Evidence |
| --- | --- | --- | --- |

### Repository visibility
| Expected | Actual | Result | Severity | Evidence |
| --- | --- | --- | --- | --- |

### Architecture checklist
| Item | Standard | Result | Severity | Evidence |
| --- | --- | --- | --- | --- |

## Security requirements
- SEC-1: <one-line requirement for a gap>

## Open questions
- <each "not sure" answer or unverified check, or None.>
```

- Keep every answer in `answers`, "not sure" included. `open_high` is informational: the contracts gate shows it and never blocks on it.
- Evidence is a `path:line`, a document section, or a resolution ("removed and rotated", "false positive: <reason>"). Never a secret value.
- One `SEC-<n>` per `gap`, numbered from 1 in check order. `contract-doc-update` copies this list into the architecture's `## Security` section.

### 6. Hand off

End with:

```md
- Report: <path>
- High gaps: <n>
- Secret scan: PASS | <n> hits resolved
- Next: pass the report to `contract-doc-update`. Commit any secret removal before continuing.
```
