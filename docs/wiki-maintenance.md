# Maintaining and publishing the documentation pages

For maintainers. The pages in [`docs/wiki/`](wiki/Home.md) are the source. The GitHub Wiki is a copy made from them, and is never edited directly.

## Status

- These pages describe v1.0.1. Their source is this repository, and the [GitHub Wiki](https://github.com/lbardelli/prodcaptain/wiki) is the published copy.
- The repository is private for now. Its Wiki needs GitHub Pro or higher, and only people with access to the repository can read it. Once the repository is public, anyone can read its Wiki, on any GitHub plan ([About wikis](https://docs.github.com/en/communities/documenting-your-project-with-wikis/about-wikis)). The pages here stay readable in the repository too.
- [`user-guide.md`](user-guide.md) stays the authoritative guide, unchanged, until the owner approves a switch.

## Change a page

1. Edit the page in `docs/wiki/` in a pull request, with the change it describes. Until the switch, update `user-guide.md` as well, as every delivery already must.
2. Keep to the rules:
   - One page answers one question, and ends with a next step.
   - Say what the current build does. Mark anything else **Not available yet**.
   - Never publish the acceptance specification, credentials, private project names or release-signing steps. The release key's fingerprint stays in the user guide.
   - File names are the title with hyphens, unique, without `\ / : * ? " < > |`, and **without the word "guide"**: the direct design path needs exactly one canonical document with it in its name.
   - Link to another page as `[Title](Page-Name.md)`, and to other documents as `../file.md`.
   - Start the page with its section's banner, `<img src="images/<section>.png" …>`. Images are PNG, because a Wiki shows no SVG, and lie in `docs/wiki/images/`. They follow the design system in `docs/design/`: navy `#0A254E`, IBM Plex Sans, 880 pixels wide, saved at twice that size, with transparent rounded corners.
   - In a diagram, blue (`work`) is ProdCaptain and its agents working, amber (`you`) is a person's turn, red (`stop`) is stopped or failed, and pale (`calm`) is the rest. Copy the `classDef` lines from another page, set no theme, and explain the colors under the diagram.
3. A new page also goes in `_Sidebar.md`. A new section also needs a card on `Home.md`, in a light and a dark version. For a renamed page, search for its old name.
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

## Publish to the GitHub Wiki

Only with the owner's explicit approval, each time. A push to the Wiki is live at once.

**Once:** turn on Wikis in the repository's settings, and create the first page in the browser. The Wiki's git repository doesn't exist before that. Under the same settings, restrict editing to collaborators.

**Each time**, on a Mac whose git can push to the repository, from any checkout of it:

```sh
git fetch origin --tags
git switch main && git pull
sh docs/wiki-publish.sh main v1.0.1
```

The first value is where the pages come from. The second is the release whose documents they link to. [`wiki-publish.sh`](wiki-publish.sh) replaces every page of the Wiki with the ones here, so an edit made in the Wiki is lost. It works in a temporary folder, lists what changes, and pushes only after you type `y`.

Afterwards look at Home, the sidebar, a page with a note and one with a diagram. Images and notes (`> [!NOTE]`) show in this private repository's Wiki, as seen on 2026-12-28.

**Roll back** by running the script again with an earlier commit as the first value. The Wiki also keeps its own history.

## Switch from the user guide

Needs its own approval.

1. Recheck every page against the guide of the release.
2. Replace `user-guide.md` with a short index of the pages. Keep the file, the heading "Installing the VS Code extension from source", which `internal/extension/extension.go` names, "Building and installing from source", which `CONTRIBUTING.md` links to, and "Repository settings", which `tools/release/release.go` names.
3. Move release signing, releasing and acceptance to a maintainers' document, `docs/maintainers/releasing.md`, and update those references.
4. Keep only the index in the profile's `context.canonical_docs`, since feature intake reads every listed file in full. Point doc triage to the pages in `context.skill_notes.project-status-doc-triage`.
5. State in a `context.rules` file that the user guide means the index and its pages.
