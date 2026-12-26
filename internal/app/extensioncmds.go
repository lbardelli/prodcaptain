package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"prodcaptain"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/extension"
	"prodcaptain/internal/skills"
)

// Error kinds of extension install and skills link.
const (
	KindExtensionRefused  = "extension_refused"
	KindSkillsLinkRefused = "skills_link_refused"
)

// extensionCommand runs `prodcaptain extension install`: it installs the VSIX
// a release binary carries with VS Code's code command, found on PATH.
func (a *app) extensionCommand(args []string) (any, error) {
	if rest := withoutJSON(args); len(rest) != 1 { // the table has checked that it is install
		return nil, errf(KindInvalidInput, "usage: prodcaptain extension install [--json]")
	}
	code, _ := doctor.LookPath("code", a.env.getenv("PATH"))
	err := extension.Install(context.Background(), a.env.vsix(), code, "")
	var r *extension.Refusal
	if errors.As(err, &r) {
		return nil, &Error{Kind: KindExtensionRefused, Message: r.Message, Next: r.Next}
	}
	if err != nil {
		return nil, err
	}
	a.text("the extension of prodcaptain %s is installed: run Developer: Reload Window in each open VS Code window", binaryVersion())
	return map[string]string{"version": binaryVersion(), "code": code}, nil
}

// vsix is the extension this binary carries, or the one a test stands in.
func (e env) vsix() []byte {
	if e.extension != nil {
		return e.extension
	}
	return prodcaptain.VSIX
}

// skillsCommand runs `prodcaptain skills link [--from <checkout>]` (ADR-013):
// it extracts the binary's skills, or takes the checkout's, and links each
// into ~/.claude/skills and ${CODEX_HOME:-~/.codex}/skills, leaving foreign
// entries untouched.
func (a *app) skillsCommand(args []string) (any, error) {
	const use = "usage: prodcaptain skills link [--from <checkout>] [--json]"
	rest := withoutJSON(args)
	if len(rest) == 0 { // the table has checked that the first is link
		return nil, errf(KindInvalidInput, "%s", use)
	}
	rest = rest[1:]
	from := ""
	for i := 0; i < len(rest); i++ {
		switch s := rest[i]; {
		case s == "--from" && i+1 < len(rest) && from == "":
			from = rest[i+1]
			i++
		case strings.HasPrefix(s, "--from=") && from == "":
			from = strings.TrimPrefix(s, "--from=")
		default:
			return nil, errf(KindInvalidInput, "%s", use)
		}
		if from == "" {
			return nil, errf(KindInvalidInput, "%s", use)
		}
	}
	if from != "" {
		var err error
		if from, err = a.resolve(from); err != nil {
			return nil, err
		}
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	targets, err := a.skillTargets()
	if err != nil {
		return nil, err
	}
	l := &skills.Linker{Home: home, Version: binaryVersion(), Content: a.env.content, From: from, Targets: targets}
	res, err := l.Run()
	var r *skills.Refusal
	if errors.As(err, &r) {
		return nil, &Error{Kind: KindSkillsLinkRefused, Message: r.Message, Next: r.Next}
	}
	if err != nil {
		return nil, err
	}
	a.text("%s -> %s", res.Current, res.Source)
	for _, lk := range res.Links {
		switch lk.Status {
		case skills.Foreign:
			a.text("left untouched: %s is not a link to %s; remove it, then run prodcaptain skills link again to link it", lk.Path, lk.Target)
		case skills.Linked:
			a.text("linked %s -> %s", lk.Path, lk.Target)
		}
	}
	a.text("%d linked, %d already linked, %d left untouched", count(res.Links, skills.Linked), count(res.Links, skills.AlreadyLinked), count(res.Links, skills.Foreign))
	return res, nil
}

// skillTargets are the folders Claude Code and Codex read skills from:
// ~/.claude/skills and ${CODEX_HOME:-~/.codex}/skills.
func (a *app) skillTargets() ([]string, error) {
	home := a.env.getenv("HOME")
	if !filepath.IsAbs(home) {
		return nil, errf(KindInvalidInput, "HOME is not an absolute path: %q", home)
	}
	codex := a.env.getenv("CODEX_HOME")
	if codex == "" {
		codex = filepath.Join(home, ".codex")
	} else if !filepath.IsAbs(codex) {
		return nil, errf(KindInvalidInput, "CODEX_HOME is not an absolute path: %q", codex)
	}
	return []string{filepath.Join(home, ".claude", "skills"), filepath.Join(codex, "skills")}, nil
}

// count is the number of links in the given state.
func count(links []skills.Link, status string) int {
	n := 0
	for _, lk := range links {
		if lk.Status == status {
			n++
		}
	}
	return n
}
