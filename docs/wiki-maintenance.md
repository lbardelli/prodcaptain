# Maintaining and publishing the documentation pages

For maintainers. The pages in [`docs/wiki/`](wiki/Home.md) are the source. A GitHub Wiki, if there is one, is a copy made from them and never edited directly.

## Status

- The pages are read in the repository. **No Wiki is published.** GitHub Free offers no Wiki for a private repository, so publishing one needs a paid plan or a public repository. Making the repository public would publish its code and history too.
- [`user-guide.md`](user-guide.md) stays the authoritative guide, unchanged, until the owner approves a switch after v1.0.0. The release issues are tested against it.

## Change a page

1. Edit the page in `docs/wiki/` in a pull request, with the change it describes. Until the switch, update `user-guide.md` as well, as every delivery already must.
2. Keep to the rules:
   - One page answers one question, and ends with a next step.
   - Say what the current build does. Mark anything else **Not available yet**.
   - Never publish the acceptance specification, credentials, private project names or release-signing steps. The release key's fingerprint stays in the user guide.
   - File names are the title with hyphens, unique, without `\ / : * ? " < > |`, and **without the word "guide"**: the direct design path needs exactly one canonical document with it in its name.
   - Link to another page as `[Title](Page-Name.md)`, and to other documents as `../file.md`.
3. A new page also goes in `_Sidebar.md` and `Home.md`. For a renamed page, search for its old name.
4. Check it:
   - every link and anchor resolves, and every page is in the sidebar;
   - every `prodcaptain` command and option is in the usage text of `internal/app/app.go` or `internal/app/accountcmds.go`;
   - changed Mermaid diagrams render on the pull request's branch on GitHub, and match the workflow file;
   - button names match `vscode/webview/` and `internal/app/`.

These checks are done by hand. A small Go tool under `tools/` could run the first two; that is separate work.

## Before each release

1. Compare the changes to `user-guide.md`, `workflows/` and the usage text since the last version named in `_Footer.md`, and update the pages.
2. Run doc triage.
3. Update the version in `_Footer.md`.

## Publish to a GitHub Wiki

Only with the owner's explicit approval, each time. A push to the Wiki's default branch is live at once.

**Once:** turn on Wikis in the repository's settings, and create the first page in the browser. The Wiki's git repository doesn't exist before that. Under the same settings, restrict editing to collaborators.

**Each time**, from a clean checkout of the release's tag:

```sh
TAG=v1.0.0
WIKI=$(mktemp -d)
git switch --detach "$TAG"
git clone https://github.com/lbardelli/ProdCaptain.wiki.git "$WIKI"
rm -f "$WIKI"/*.md
for f in docs/wiki/*.md; do
  sed -E \
    -e 's/\]\(([A-Za-z0-9_-]+)\.md(#[^)]*)?\)/](\1\2)/g' \
    -e "s#\]\(\.\./#](https://github.com/lbardelli/ProdCaptain/blob/$TAG/docs/#g" \
    "$f" > "$WIKI/$(basename "$f")"
done
git -C "$WIKI" add -A
git -C "$WIKI" diff --cached --stat
```

Read the diff. Then, once approved:

```sh
git -C "$WIKI" commit -m "Publish the documentation of $TAG"
git -C "$WIKI" push
```

On the first publication, look at Home, the sidebar, one page with an alert and one with a diagram before you announce it. Whether GitHub Wikis show alerts (`> [!NOTE]`) in color hasn't been confirmed. Without color they still read as quotes.

**Roll back** by publishing the earlier tag again, or `git -C "$WIKI" revert HEAD` and push.

## Switch from the user guide, after v1.0.0

Needs its own approval.

1. Recheck every page against the guide of the release.
2. Replace `user-guide.md` with a short index of the pages. Keep the file, the heading "Installing the VS Code extension from source", which `internal/extension/extension.go` names, "Building and installing from source", which the README links to, and "Repository settings", which `tools/release/release.go` names.
3. Move release signing, releasing and acceptance to a maintainers' document, `docs/releasing.md`, and update those references.
4. Keep only the index in the profile's `context.canonical_docs`, since feature intake reads every listed file in full. Point doc triage to the pages in `context.skill_notes.project-status-doc-triage`.
5. State in a `context.rules` file that the user guide means the index and its pages.
