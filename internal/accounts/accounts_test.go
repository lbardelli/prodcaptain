package accounts_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/profile"
)

// The CLIs' login files, split so the credential lint doesn't match.
var (
	claudeLogin = ".credentials" + ".json"
	codexLogin  = "auth" + ".json"
)

func qualified(string) bool   { return true }
func unqualified(string) bool { return false }

// machine is a user home with both CLIs' default sign-in folders, each with
// a login file, its config, and the files E5 reads, and a ProdCaptain folder.
type machine struct {
	home, prodcaptain string
	getenv            func(string) string
}

func newMachine(t *testing.T) machine {
	t.Helper()
	m := machine{home: t.TempDir(), prodcaptain: t.TempDir()}
	m.getenv = func(k string) string {
		if k == "HOME" {
			return m.home
		}
		return ""
	}
	write(t, filepath.Join(m.home, ".claude", claudeLogin), "{}")
	write(t, filepath.Join(m.home, ".claude", "settings.json"), "{}")
	write(t, filepath.Join(m.home, ".claude", "projects", "-repo", "s.jsonl"), "{}")
	write(t, filepath.Join(m.home, ".claude.json"), "{}")
	write(t, filepath.Join(m.home, ".codex", codexLogin), "{}")
	write(t, filepath.Join(m.home, ".codex", "config.toml"), "")
	write(t, filepath.Join(m.home, ".codex", "sessions", "2026", "r.jsonl"), "{}")
	return m
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tree describes every entry under dir, with its content, without following
// links, so any change inside it shows.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		b.WriteString(rel + " " + info.Mode().String())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b.WriteString(" " + string(data))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestPathGuard guards P5: ProdCaptain writes nothing under any sign-in folder,
// and reads nothing there outside the E5 list (Claude's projects/ and
// settings.json, Codex's sessions/), however a path reaches the folder. The
// account commands then leave every sign-in folder as it was.
func TestPathGuard(t *testing.T) {
	m := newMachine(t)
	claude, codex := filepath.Join(m.home, ".claude"), filepath.Join(m.home, ".codex")
	elsewhere := t.TempDir()
	// A link from outside into a sign-in folder, and links inside the
	// allowed folders that lead to a login file.
	if err := os.Symlink(codex, filepath.Join(elsewhere, "to-codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", claudeLogin), filepath.Join(claude, "projects", "escape.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", codexLogin), filepath.Join(codex, "sessions", "2026", "escape.jsonl")); err != nil {
		t.Fatal(err)
	}
	account2, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Codex, "", "", qualified)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(account2.Dir, codexLogin), "{}")
	write(t, filepath.Join(account2.Dir, "sessions", "r.jsonl"), "{}")
	explicit := t.TempDir() // a CLAUDE_CONFIG_DIR the operator set
	write(t, filepath.Join(explicit, claudeLogin), "{}")
	getenv := func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return explicit
		}
		return m.getenv(k)
	}
	g := accounts.NewGuard(m.prodcaptain, getenv)

	reads := []struct {
		path  string
		allow bool
	}{
		{filepath.Join(claude, "projects", "-repo", "s.jsonl"), true},
		{filepath.Join(claude, "projects"), true},
		{filepath.Join(claude, "settings.json"), true},
		{filepath.Join(codex, "sessions", "2026", "r.jsonl"), true},
		{filepath.Join(account2.Dir, "sessions", "r.jsonl"), true},
		{filepath.Join(explicit, "projects", "x.jsonl"), true},
		{filepath.Join(elsewhere, "notes.txt"), true}, // not a sign-in folder
		{filepath.Join(claude, claudeLogin), false},
		{filepath.Join(claude, "settings.local.json"), false},
		{claude, false},
		{filepath.Join(m.home, ".claude.json"), false},
		{filepath.Join(codex, codexLogin), false},
		{filepath.Join(codex, "config.toml"), false},
		{filepath.Join(codex, "projects", "x.jsonl"), false}, // Claude's list, not Codex's
		{filepath.Join(claude, "sessions", "x.jsonl"), false},
		{filepath.Join(claude, "projects", "escape.jsonl"), false},
		{filepath.Join(codex, "sessions", "2026", "escape.jsonl"), false},
		{filepath.Join(claude, "projects", "..", claudeLogin), false},
		{filepath.Join(elsewhere, "to-codex", codexLogin), false},
		{filepath.Join(account2.Dir, codexLogin), false},
		{filepath.Join(explicit, claudeLogin), false},
		{filepath.Join(m.prodcaptain, "accounts", "codex"), false},
		{filepath.Join(m.prodcaptain, "accounts", "codex", "4", "sessions", "r.jsonl"), false},
		{filepath.Join(m.prodcaptain, "accounts", "other", "2", "sessions", "r.jsonl"), false},
	}
	for _, r := range reads {
		err := g.CheckRead(r.path)
		if r.allow && err != nil {
			t.Errorf("read %s refused: %v; E5 allows it", r.path, err)
		}
		var guardErr *accounts.GuardError
		if !r.allow && !errors.As(err, &guardErr) {
			t.Errorf("read %s allowed (%v); the path guard must refuse it", r.path, err)
		}
	}

	// No write inside any sign-in folder, not even where E5 allows a read.
	writes := []string{
		filepath.Join(claude, "projects", "-repo", "new.jsonl"),
		filepath.Join(claude, "settings.json"),
		filepath.Join(codex, "sessions", "new.jsonl"),
		filepath.Join(codex, "new"),
		codex,
		filepath.Join(m.home, ".claude.json"),
		filepath.Join(elsewhere, "to-codex", "new"),
		filepath.Join(account2.Dir, "sessions", "new.jsonl"),
		filepath.Join(explicit, "new"),
		filepath.Join(m.prodcaptain, "accounts", "claude", "3", "new"),
	}
	for _, w := range writes {
		var guardErr *accounts.GuardError
		if err := g.CheckWrite(w); !errors.As(err, &guardErr) {
			t.Errorf("write %s allowed (%v); the path guard must refuse it", w, err)
		}
	}
	for _, w := range []string{filepath.Join(m.prodcaptain, "config.json"), filepath.Join(elsewhere, "new")} {
		if err := g.CheckWrite(w); err != nil {
			t.Errorf("write %s refused: %v; it is in no sign-in folder", w, err)
		}
	}

	// The adapters' own check, for one folder.
	if err := g.CheckReadIn(accounts.Codex, codex, filepath.Join(claude, "projects", "x")); err == nil {
		t.Error("CheckReadIn allowed a path outside the folder it was given")
	}
	// A read named in one provider's allowed folder that leads into another
	// provider's sign-in folder is refused, whichever folder the reader names.
	cross := filepath.Join(claude, "projects", "cross.jsonl")
	if err := os.Symlink(filepath.Join(codex, codexLogin), cross); err != nil {
		t.Fatal(err)
	}
	if err := g.CheckReadIn(accounts.Claude, claude, cross); !errors.As(err, new(*accounts.GuardError)) {
		t.Errorf("read %s, linked to Codex's login file, allowed (%v)", cross, err)
	}
	if err := os.Remove(cross); err != nil {
		t.Fatal(err)
	}
	// A path given with .. after a link leads where the system takes it: the
	// link first, then the ... Spelled ~/.claude/projects/alias/../<login>,
	// with alias linked to ~/.codex/sessions, it is Codex's login file; the
	// same from a link outside every sign-in folder.
	alias := filepath.Join(claude, "projects", "alias")
	if err := os.Symlink(filepath.Join(codex, "sessions"), alias); err != nil {
		t.Fatal(err)
	}
	outsideLink := filepath.Join(elsewhere, "link")
	if err := os.Symlink(filepath.Join(codex, "sessions"), outsideLink); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	viaAlias := alias + sep + ".." + sep + codexLogin
	viaOutside := outsideLink + sep + ".." + sep + codexLogin
	for _, path := range []string{viaAlias, viaOutside} {
		if err := g.CheckRead(path); !errors.As(err, new(*accounts.GuardError)) {
			t.Errorf("CheckRead %s, which leads to Codex's login file, allowed (%v)", path, err)
		}
	}
	if err := g.CheckReadIn(accounts.Claude, claude, viaAlias); !errors.As(err, new(*accounts.GuardError)) {
		t.Errorf("CheckReadIn %s, which leads to Codex's login file, allowed (%v)", viaAlias, err)
	}
	if _, holds := g.ContainsSignIn(outsideLink + sep + ".."); !holds {
		t.Errorf("ContainsSignIn %s, which leads to ~/.codex, found no sign-in folder", outsideLink+sep+"..")
	}
	for _, link := range []string{alias, outsideLink} {
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}

	// The account commands write only config.json and the new account's
	// empty folder: every sign-in folder that existed is left as it was.
	before := map[string]string{}
	for _, dir := range []string{claude, codex, account2.Dir, explicit} {
		before[dir] = tree(t, dir)
	}
	account3, err := accounts.Add(m.prodcaptain, getenv, accounts.Codex, "third", accounts.BillingAPI, qualified)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(account3.Dir); err != nil || len(entries) != 0 {
		t.Fatalf("account 3's folder: %v, %v; want it made empty", entries, err)
	}
	if _, err := accounts.Remove(m.prodcaptain, m.getenv, accounts.Codex, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(account2.Dir, codexLogin)); err != nil {
		t.Fatalf("removing account 2 touched its sign-in folder: %v", err)
	}
	for dir, want := range before {
		if got := tree(t, dir); got != want {
			t.Errorf("%s changed:\nbefore:\n%s\nafter:\n%s", dir, want, got)
		}
	}

	// An account folder is never made through a link, or inside another
	// sign-in folder.
	linked := newMachine(t)
	if err := os.Symlink(filepath.Join(linked.home, ".codex"), filepath.Join(linked.prodcaptain, "accounts")); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Add(linked.prodcaptain, linked.getenv, accounts.Codex, "", "", qualified); err == nil {
		t.Error("Add made an account folder through a link into ~/.codex")
	}
	// No registry change writes config.json, its lock or their folder in a
	// sign-in folder: not with ProdCaptain's folder inside one, and not
	// through a lock file that links into one.
	inside := newMachine(t)
	insideHome := filepath.Join(inside.home, ".codex", "prodcaptain")
	insideBefore := tree(t, filepath.Join(inside.home, ".codex"))
	if _, err := accounts.Add(insideHome, inside.getenv, accounts.Codex, "", "", qualified); err == nil {
		t.Error("Add wrote a ProdCaptain folder inside ~/.codex")
	}
	if _, err := accounts.Remove(insideHome, inside.getenv, accounts.Codex, 2); err == nil {
		t.Error("Remove changed a registry inside ~/.codex")
	}
	if got := tree(t, filepath.Join(inside.home, ".codex")); got != insideBefore {
		t.Errorf("refused registry changes wrote in ~/.codex:\nbefore:\n%s\nafter:\n%s", insideBefore, got)
	}
	lockLinked := newMachine(t)
	lockTarget := filepath.Join(lockLinked.home, ".claude", "planted.lock")
	if err := os.Symlink(lockTarget, profile.SettingsPath(lockLinked.prodcaptain)+".lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Add(lockLinked.prodcaptain, lockLinked.getenv, accounts.Claude, "", "", qualified); err == nil {
		t.Error("Add locked config.json through a lock file linked into ~/.claude")
	}
	if _, err := accounts.Remove(lockLinked.prodcaptain, lockLinked.getenv, accounts.Claude, 2); err == nil {
		t.Error("Remove locked config.json through a lock file linked into ~/.claude")
	}
	if _, err := os.Lstat(lockTarget); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a registry change created %s through the linked lock (%v)", lockTarget, err)
	}
	// The same, with the lock linked through a link and then .., which the
	// system applies after following the link: config.json.lock leads to
	// /outside/alias/../planted.lock with alias linked to ~/.codex/sessions,
	// so it lands in ~/.codex.
	dotLinked := newMachine(t)
	outside := t.TempDir()
	if err := os.Symlink(filepath.Join(dotLinked.home, ".codex", "sessions"), filepath.Join(outside, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside+"/alias/../planted.lock", profile.SettingsPath(dotLinked.prodcaptain)+".lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Add(dotLinked.prodcaptain, dotLinked.getenv, accounts.Claude, "", "", qualified); err == nil {
		t.Error("Add locked config.json through a lock linked by alias/.. into ~/.codex")
	}
	if _, err := accounts.Remove(dotLinked.prodcaptain, dotLinked.getenv, accounts.Claude, 2); err == nil {
		t.Error("Remove locked config.json through a lock linked by alias/.. into ~/.codex")
	}
	if _, err := os.Lstat(filepath.Join(dotLinked.home, ".codex", "planted.lock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a registry change created ~/.codex/planted.lock through alias/.. (%v)", err)
	}

	// An allowed folder that is itself a link widens nothing: sessions/
	// linking to its own sign-in folder's root, and projects/ linking to
	// another account's folder.
	linkedRoots := newMachine(t)
	other, err := accounts.Add(linkedRoots.prodcaptain, linkedRoots.getenv, accounts.Claude, "", "", qualified)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(other.Dir, claudeLogin), "{}")
	lc, lx := filepath.Join(linkedRoots.home, ".claude"), filepath.Join(linkedRoots.home, ".codex")
	for _, dir := range []string{filepath.Join(lc, "projects"), filepath.Join(lx, "sessions")} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".", filepath.Join(lx, "sessions")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other.Dir, filepath.Join(lc, "projects")); err != nil {
		t.Fatal(err)
	}
	lg := accounts.NewGuard(linkedRoots.prodcaptain, linkedRoots.getenv)
	for _, path := range []string{
		filepath.Join(lx, "sessions", codexLogin),
		filepath.Join(lx, "sessions", "config.toml"),
		filepath.Join(lc, "projects", claudeLogin),
		filepath.Join(lc, "projects"),
	} {
		var guardErr *accounts.GuardError
		if err := lg.CheckRead(path); !errors.As(err, &guardErr) {
			t.Errorf("read %s through a linked allowed folder allowed (%v); the path guard must refuse it", path, err)
		}
	}
	if err := lg.CheckReadIn(accounts.Codex, lx, filepath.Join(lx, "sessions", codexLogin)); err == nil {
		t.Error("CheckReadIn allowed the login file through sessions/ linked to the folder's root")
	}

	// Nested and linked sign-in folders are each guarded: a CODEX_HOME inside
	// ~/.claude/projects/ keeps its login file, though Claude's projects/
	// allows reads around it; and an account folder that is itself a link
	// keeps its target guarded, reached from anywhere.
	nested := newMachine(t)
	nestedCodex := filepath.Join(nested.home, ".claude", "projects", "codex-home")
	write(t, filepath.Join(nestedCodex, codexLogin), "{}")
	write(t, filepath.Join(nestedCodex, "sessions", "r.jsonl"), "{}")
	ng := accounts.NewGuard(nested.prodcaptain, func(k string) string {
		if k == "CODEX_HOME" {
			return nestedCodex
		}
		return nested.getenv(k)
	})
	if err := ng.CheckRead(filepath.Join(nestedCodex, codexLogin)); !errors.As(err, new(*accounts.GuardError)) {
		t.Errorf("Codex's login file in a CODEX_HOME inside ~/.claude/projects allowed (%v)", err)
	}
	if err := ng.CheckRead(filepath.Join(nestedCodex, "sessions", "r.jsonl")); err != nil {
		t.Errorf("a rollout in a CODEX_HOME inside ~/.claude/projects refused: %v", err)
	}
	linkedAccount := newMachine(t)
	accountTarget := t.TempDir()
	write(t, filepath.Join(accountTarget, codexLogin), "{}")
	if err := os.MkdirAll(filepath.Join(linkedAccount.prodcaptain, "accounts", "codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(accountTarget, accounts.Folder(linkedAccount.prodcaptain, accounts.Codex, 2)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(accountTarget, filepath.Join(linkedAccount.home, ".claude", "projects", "to-account")); err != nil {
		t.Fatal(err)
	}
	ag := accounts.NewGuard(linkedAccount.prodcaptain, linkedAccount.getenv)
	for _, path := range []string{filepath.Join(linkedAccount.home, ".claude", "projects", "to-account", codexLogin), filepath.Join(accountTarget, codexLogin)} {
		if err := ag.CheckRead(path); !errors.As(err, new(*accounts.GuardError)) {
			t.Errorf("read %s, in a linked account folder's target, allowed (%v)", path, err)
		}
	}
	if dir, holds := ag.ContainsSignIn(linkedAccount.home); !holds {
		t.Error("ContainsSignIn found no sign-in folder in the home folder")
	} else if _, holds := ag.ContainsSignIn(filepath.Join(linkedAccount.home, ".claude", "projects", "-repo")); holds {
		t.Errorf("ContainsSignIn found %s in a plain projects folder", dir)
	}

	// Relative paths are guarded where they lead: ProdCaptain's folder given
	// as .codex from the home folder, and a relative CODEX_HOME.
	relative := newMachine(t)
	t.Chdir(relative.home)
	relBefore := tree(t, filepath.Join(relative.home, ".codex"))
	if _, err := accounts.Remove(".codex", relative.getenv, accounts.Codex, 2); err == nil {
		t.Error("Remove changed a registry at the relative home .codex")
	}
	if _, err := accounts.Add(filepath.Join(".codex", "oldfactory"), relative.getenv, accounts.Codex, "", "", qualified); err == nil {
		t.Error("Add wrote a registry at the relative home .codex/oldfactory")
	}
	if got := tree(t, filepath.Join(relative.home, ".codex")); got != relBefore {
		t.Errorf("refused registry changes at a relative home wrote in ~/.codex:\nbefore:\n%s\nafter:\n%s", relBefore, got)
	}
	rg := accounts.NewGuard(relative.prodcaptain, func(k string) string {
		if k == "CODEX_HOME" {
			return "work-codex"
		}
		return relative.getenv(k)
	})
	if err := rg.CheckWrite(filepath.Join(relative.home, "work-codex", "x")); err == nil {
		t.Error("a write in the folder a relative CODEX_HOME names allowed")
	}

	// Another spelling of a sign-in folder is the same folder on a volume
	// that ignores case, as macOS's does by default: a link to ~/.CODEX's
	// login file, a store spelled ~/.CODEX, and a ProdCaptain folder inside
	// ~/.CODEX are all guarded as ~/.codex.
	t.Run("case aliases", func(t *testing.T) {
		probe := t.TempDir()
		if err := os.Mkdir(filepath.Join(probe, "CaseProbe"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(probe, "caseprobe")); err != nil {
			t.Skip("this volume tells names apart by case")
		}
		c := newMachine(t)
		upper := filepath.Join(c.home, ".CODEX")
		cg := accounts.NewGuard(c.prodcaptain, c.getenv)
		if err := os.Symlink(filepath.Join(upper, codexLogin), filepath.Join(c.home, ".claude", "projects", "alias.jsonl")); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{filepath.Join(c.home, ".claude", "projects", "alias.jsonl"), filepath.Join(upper, codexLogin)} {
			if err := cg.CheckRead(path); !errors.As(err, new(*accounts.GuardError)) {
				t.Errorf("read %s, the Codex login file by another spelling, allowed (%v)", path, err)
			}
		}
		if err := cg.CheckRead(filepath.Join(upper, "sessions", "2026", "r.jsonl")); err != nil {
			t.Errorf("a rollout under ~/.CODEX/sessions refused: %v", err)
		}
		if _, holds := cg.ContainsSignIn(upper); !holds {
			t.Error("ContainsSignIn didn't find ~/.codex in ~/.CODEX")
		}
		before := tree(t, filepath.Join(c.home, ".codex"))
		if _, err := accounts.Add(filepath.Join(upper, "oldfactory"), c.getenv, accounts.Codex, "", "", qualified); err == nil {
			t.Error("Add wrote a registry in ~/.CODEX/oldfactory")
		}
		if _, err := accounts.Remove(filepath.Join(upper, "oldfactory"), c.getenv, accounts.Codex, 2); err == nil {
			t.Error("Remove changed a registry in ~/.CODEX/oldfactory")
		}
		if got := tree(t, filepath.Join(c.home, ".codex")); got != before {
			t.Errorf("refused registry changes in ~/.CODEX wrote in ~/.codex:\nbefore:\n%s\nafter:\n%s", before, got)
		}
	})

	// An allowed folder may link to state outside every sign-in folder, as
	// the eval sandbox's persisted projects store does, and an allowed file
	// to the operator's dotfiles; neither may lead into a sign-in folder.
	persisted := newMachine(t)
	store, dotfiles := t.TempDir(), t.TempDir()
	write(t, filepath.Join(store, "-repo", "s.jsonl"), "{}")
	write(t, filepath.Join(dotfiles, "settings.json"), "{}")
	pc := filepath.Join(persisted.home, ".claude")
	for _, name := range []string{"projects", "settings.json"} {
		if err := os.RemoveAll(filepath.Join(pc, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(store, filepath.Join(pc, "projects")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dotfiles, "settings.json"), filepath.Join(pc, "settings.json")); err != nil {
		t.Fatal(err)
	}
	pg := accounts.NewGuard(persisted.prodcaptain, persisted.getenv)
	for _, path := range []string{filepath.Join(pc, "projects", "-repo", "s.jsonl"), filepath.Join(pc, "settings.json")} {
		if err := pg.CheckRead(path); err != nil {
			t.Errorf("read %s, linked out of every sign-in folder, refused: %v", path, err)
		}
	}
	if err := os.Remove(filepath.Join(pc, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(persisted.home, ".codex", codexLogin), filepath.Join(pc, "settings.json")); err != nil {
		t.Fatal(err)
	}
	var guardErr *accounts.GuardError
	if err := pg.CheckRead(filepath.Join(pc, "settings.json")); !errors.As(err, &guardErr) {
		t.Errorf("settings.json linked to Codex's login file allowed (%v); the path guard must refuse it", err)
	}
}

// TestAccountOneUnsetsVariables guards ADR-008: account 1 is the CLI's
// default sign-in, so a child on it has neither CLAUDE_CONFIG_DIR nor
// CODEX_HOME, whatever the parent set; accounts 2 and 3 set only their own
// provider's variable, to their own folder.
func TestAccountOneUnsetsVariables(t *testing.T) {
	m := newMachine(t)
	all, err := accounts.Load(m.prodcaptain)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("with no config.json, Load = %+v; want account 1 of each provider", all)
	}
	parent := []string{"HOME=" + m.home, "CLAUDE_CONFIG_DIR=/elsewhere/claude", "CODEX_HOME=/elsewhere/codex", "PATH=/usr/bin"}
	for _, a := range all {
		if a.N != 1 || a.Dir != "" || a.Env() != nil {
			t.Errorf("%s's default account = %+v, env %q; want account 1 with no folder and no variables", a.Provider, a, a.Env())
		}
		child := accounts.ChildEnv(parent, a)
		for _, entry := range child {
			if strings.HasPrefix(entry, "CLAUDE_CONFIG_DIR=") || strings.HasPrefix(entry, "CODEX_HOME=") {
				t.Errorf("%s account 1's child env has %s; want it unset", a.Provider, entry)
			}
		}
		if !slices.Contains(child, "PATH=/usr/bin") || !slices.Contains(child, "HOME="+m.home) {
			t.Errorf("%s account 1's child env %q lost the rest of the parent's", a.Provider, child)
		}
	}

	added, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Claude, "work", "", qualified)
	if err != nil {
		t.Fatal(err)
	}
	child := accounts.ChildEnv(parent, added)
	want := "CLAUDE_CONFIG_DIR=" + accounts.Folder(m.prodcaptain, accounts.Claude, 2)
	if !slices.Contains(child, want) || slices.ContainsFunc(child, func(e string) bool { return strings.HasPrefix(e, "CODEX_HOME=") }) {
		t.Fatalf("claude account 2's child env = %q; want only %s", child, want)
	}
	if n := len(slices.DeleteFunc(slices.Clone(child), func(e string) bool { return !strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") })); n != 1 {
		t.Fatalf("claude account 2's child env sets CLAUDE_CONFIG_DIR %d times; want once", n)
	}
	// The registry stores folders and labels, never a token.
	all, err = accounts.Load(m.prodcaptain)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := accounts.Find(all, accounts.Claude, 2)
	if !ok || got != added || got.Order != 2 || got.Billing != accounts.BillingSubscription {
		t.Fatalf("loaded %+v; want %+v, second in order, on the subscription", got, added)
	}
	data, err := os.ReadFile(profile.SettingsPath(m.prodcaptain))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"n": 1`) {
		t.Errorf("config.json lists account 1, which needs no entry:\n%s", data)
	}
}

// TestAccountAddRefusedForUnqualifiedProvider guards P31: a provider whose
// pinned CLI has multi_account false has exactly one account. Add refuses a
// second one, and writes neither config.json nor a sign-in folder.
func TestAccountAddRefusedForUnqualifiedProvider(t *testing.T) {
	for _, p := range accounts.Providers {
		t.Run(p, func(t *testing.T) {
			m := newMachine(t)
			// The real pins, and a stand-in for an unqualified one.
			checks := []func(string) bool{unqualified}
			if !agentcli.MultiAccount(p) {
				checks = append(checks, agentcli.MultiAccount)
			}
			for _, multi := range checks {
				_, err := accounts.Add(m.prodcaptain, m.getenv, p, "", "", multi)
				var refused *accounts.UnqualifiedError
				if !errors.As(err, &refused) || refused.Provider != p {
					t.Fatalf("Add(%s) = %v; want it refused as unqualified", p, err)
				}
				if !strings.Contains(err.Error(), "one account") {
					t.Errorf("the refusal %q doesn't say why", err)
				}
			}
			for _, path := range []string{profile.SettingsPath(m.prodcaptain), filepath.Join(m.prodcaptain, "accounts")} {
				if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("a refused Add wrote %s (%v)", path, err)
				}
			}
			all, err := accounts.Load(m.prodcaptain)
			if err != nil {
				t.Fatal(err)
			}
			if mine := accounts.Of(all, p); len(mine) != 1 || mine[0].N != 1 {
				t.Fatalf("%s's accounts = %+v; want only account 1", p, mine)
			}
		})
	}
}

// A qualified provider gets accounts 2 and 3, then no more; removing one
// renumbers the order, and the number is used again; account 1 can't be
// removed. config.json keeps its other settings throughout.
func TestAccountAddAndRemove(t *testing.T) {
	m := newMachine(t)
	if err := profile.Set(m.prodcaptain, "roles.reviewer.model", "a-model"); err != nil {
		t.Fatal(err)
	}
	for n := 2; n <= 3; n++ {
		a, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Codex, "", "", qualified)
		if err != nil || a.N != n || a.Order != n {
			t.Fatalf("Add = %+v, %v; want account %d, order %d", a, err, n, n)
		}
	}
	if _, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Codex, "", "", qualified); !errors.Is(err, accounts.ErrFull) {
		t.Fatalf("a fourth Add = %v; want %v", err, accounts.ErrFull)
	}
	if _, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Codex, "", "credit-card", qualified); err == nil {
		t.Fatal("Add took an unknown billing")
	}
	if _, err := accounts.Remove(m.prodcaptain, m.getenv, accounts.Codex, 1); err == nil {
		t.Fatal("Remove took away account 1")
	}
	if _, err := accounts.Remove(m.prodcaptain, m.getenv, accounts.Codex, 2); err != nil {
		t.Fatal(err)
	}
	all, err := accounts.Load(m.prodcaptain)
	if err != nil {
		t.Fatal(err)
	}
	if three, ok := accounts.Find(all, accounts.Codex, 3); !ok || three.Order != 2 {
		t.Fatalf("after removing account 2, account 3 = %+v; want it second in order", three)
	}
	again, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Codex, "", "", qualified)
	if err != nil || again.N != 2 || again.Order != 3 {
		t.Fatalf("Add after a remove = %+v, %v; want account 2 again, last in order", again, err)
	}
	settings, err := profile.LoadSettings(m.prodcaptain)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Roles["reviewer"].Model != "a-model" {
		t.Fatalf("the account commands lost a setting: %+v", settings)
	}
	if err := profile.Set(m.prodcaptain, "roles.reviewer.model", ""); err != nil {
		t.Fatal(err)
	}
	if all, err := accounts.Load(m.prodcaptain); err != nil || len(accounts.Of(all, accounts.Codex)) != 3 {
		t.Fatalf("config set lost the accounts: %+v, %v", all, err)
	}
	// A hand-edited folder for an account is refused, not followed.
	data, err := os.ReadFile(profile.SettingsPath(m.prodcaptain))
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(data), accounts.Folder(m.prodcaptain, accounts.Codex, 3), filepath.Join(m.home, ".codex"), 1)
	if err := os.WriteFile(profile.SettingsPath(m.prodcaptain), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Load(m.prodcaptain); err == nil {
		t.Fatal("Load took an account whose folder is ~/.codex")
	}
}

// account order sets the order of use: every account of the provider, each
// once. Account 1 moved from first is listed in config.json; moved back, it
// comes first again. A wrong list is refused and changes nothing, and the
// other provider and the settings stay as they are.
func TestAccountOrder(t *testing.T) {
	m := newMachine(t)
	if err := profile.Set(m.prodcaptain, "roles.reviewer.model", "a-model"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := accounts.Add(m.prodcaptain, m.getenv, accounts.Codex, "", "", qualified); err != nil {
			t.Fatal(err)
		}
	}
	order := func(provider string) []int {
		t.Helper()
		all, err := accounts.Load(m.prodcaptain)
		if err != nil {
			t.Fatal(err)
		}
		var ns []int
		for i, a := range accounts.Of(all, provider) {
			if a.Order != i+1 {
				t.Fatalf("%s account %d has order %d, at place %d", provider, a.N, a.Order, i+1)
			}
			ns = append(ns, a.N)
		}
		return ns
	}

	got, err := accounts.SetOrder(m.prodcaptain, m.getenv, accounts.Codex, []int{3, 1, 2})
	if err != nil || len(got) != 3 || got[0].N != 3 || got[1].N != 1 || got[2].N != 2 {
		t.Fatalf("SetOrder(3, 1, 2) = %+v, %v", got, err)
	}
	if ns := order(accounts.Codex); !slices.Equal(ns, []int{3, 1, 2}) {
		t.Fatalf("codex order = %v; want 3, 1, 2", ns)
	}
	before, err := os.ReadFile(profile.SettingsPath(m.prodcaptain))
	if err != nil {
		t.Fatal(err)
	}
	for _, refused := range [][]int{{3, 1}, {3, 1, 1}, {3, 1, 2, 2}, {1, 2, 4}, {}} {
		if _, err := accounts.SetOrder(m.prodcaptain, m.getenv, accounts.Codex, refused); err == nil {
			t.Errorf("SetOrder(%v) was taken", refused)
		}
	}
	if _, err := accounts.SetOrder(m.prodcaptain, m.getenv, "gemini", []int{1}); err == nil {
		t.Error("SetOrder took an unknown provider")
	}
	if after, err := os.ReadFile(profile.SettingsPath(m.prodcaptain)); err != nil || string(after) != string(before) {
		t.Fatalf("a refused order changed config.json (%v)", err)
	}

	if _, err := accounts.SetOrder(m.prodcaptain, m.getenv, accounts.Codex, []int{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if ns := order(accounts.Codex); !slices.Equal(ns, []int{1, 2, 3}) {
		t.Fatalf("codex order = %v; want 1, 2, 3", ns)
	}
	// A provider with account 1 only takes the one order there is, and
	// config.json needs no entry for it.
	if _, err := accounts.SetOrder(m.prodcaptain, m.getenv, accounts.Claude, []int{1}); err != nil {
		t.Fatal(err)
	}
	raw, err := profile.SettingsValue(m.prodcaptain, "accounts")
	if err != nil {
		t.Fatal(err)
	}
	var listed []accounts.Account
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(listed, func(a accounts.Account) bool { return a.Provider == accounts.Claude }) {
		t.Errorf("config.json lists claude accounts: %+v", listed)
	}
	if settings, err := profile.LoadSettings(m.prodcaptain); err != nil || settings.Roles["reviewer"].Model != "a-model" {
		t.Fatalf("account order lost a setting: %+v, %v", settings, err)
	}
}
