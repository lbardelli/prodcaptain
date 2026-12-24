package profile

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// contractsProfile is a valid profile of id at worktree, with the context
// given.
func contractsProfile(id, worktree, context string) string {
	return `{"version": 1, "id": "` + id + `", "worktree": ` + strconv.Quote(worktree) + `, "lifecycle": "active",
  "context": ` + context + `,
  "github": {"repo": "o/` + id + `", "base_branch": "main"},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`
}

// holderOf loads id from home and follows its link.
func holderOf(t *testing.T, home, id string) (Holder, error) {
	t.Helper()
	p, err := Load(home, id)
	if err != nil {
		t.Fatal(err)
	}
	pr, err := p.Project()
	if err != nil {
		t.Fatal(err)
	}
	return Contracts(home, p, pr)
}

// #182: a profile holds its own contracts, or links, once, the project that
// holds them. A link to itself, to a profile that doesn't exist or to one
// that links in turn is refused with what to correct.
func TestContractsHolder(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "design", contractsProfile("design", checkout(t), `{"docs": [{"role": "architecture", "path": "docs/architecture.md"}]}`))
	writeProfile(t, home, "code", contractsProfile("code", checkout(t), `{"docs": [], "contracts_project": "design"}`))
	writeProfile(t, home, "empty", contractsProfile("empty", checkout(t), `{"docs": []}`))
	writeProfile(t, home, "self", contractsProfile("self", checkout(t), `{"docs": [], "contracts_project": "self"}`))
	writeProfile(t, home, "gone", contractsProfile("gone", checkout(t), `{"docs": [], "contracts_project": "nowhere"}`))
	writeProfile(t, home, "chain", contractsProfile("chain", checkout(t), `{"docs": [], "contracts_project": "code"}`))

	if h, err := holderOf(t, home, "design"); err != nil || h.ID() != "design" || h.Linked || !h.Mapped() {
		t.Errorf("design's holder = %s linked=%t mapped=%t, %v; want itself, mapped", h.Profile.ID, h.Linked, h.Mapped(), err)
	}
	if h, err := holderOf(t, home, "code"); err != nil || h.ID() != "design" || !h.Linked || !h.Mapped() {
		t.Errorf("code's holder = %+v, %v; want design, linked and mapped", h, err)
	}
	if h, err := holderOf(t, home, "empty"); err != nil || h.ID() != "empty" || h.Mapped() {
		t.Errorf("empty's holder = %+v, %v; want itself, with no role mapped", h, err)
	}
	for id, want := range map[string]string{
		"self":  "names itself",
		"gone":  "create that project's profile",
		"chain": "takes them from design in turn",
	} {
		if _, err := holderOf(t, home, id); !errors.Is(err, ErrHolder) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "context.contracts_project") {
			t.Errorf("%s's holder: %v; want ErrHolder saying %q and what to correct", id, err, want)
		}
	}

	// A link beside documents of its own is refused; following the fix, an
	// empty context.docs, clears it (R1-4).
	both := t.TempDir()
	writeProfile(t, both, "design", contractsProfile("design", checkout(t), `{"docs": [{"role": "architecture", "path": "docs/architecture.md"}]}`))
	worktree := checkout(t)
	writeProfile(t, both, "both", contractsProfile("both", worktree, `{"docs": [{"role": "brief", "path": "docs/brief.md"}], "contracts_project": "design"}`))
	if _, err := Load(both, "both"); err == nil || !strings.Contains(err.Error(), "context.contracts_project") || !strings.Contains(err.Error(), "context.docs must be empty") {
		t.Errorf("a link beside a mapped document loaded: %v; want it refused, saying to empty context.docs", err)
	}
	writeProfile(t, both, "both", contractsProfile("both", worktree, `{"docs": [], "contracts_project": "design"}`))
	if h, err := holderOf(t, both, "both"); err != nil || h.ID() != "design" {
		t.Errorf("with context.docs emptied, both's holder = %+v, %v; want design", h, err)
	}

	list, err := List(home)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range list {
		ids = append(ids, s.ID+":"+s.Linked)
	}
	if want := []string{"chain:code", "code:design", "design:", "empty:", "gone:nowhere", "self:self"}; !slices.Equal(ids, want) {
		t.Errorf("List = %v; want %v", ids, want)
	}
}

// #182: SetContracts maps the documents or links the holder, never both,
// keeps every other field, and refuses a profile the schema rejects,
// leaving the file as it was.
func TestSetContracts(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "design", contractsProfile("design", checkout(t), `{"docs": [{"role": "architecture", "path": "docs/architecture.md"}]}`))
	writeProfile(t, home, "code", contractsProfile("code", checkout(t), `{"docs": [], "plans_dir": "docs/specs"}`))
	p, err := Load(home, "code")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetContracts(home, p, DefaultDocs(), "design"); err == nil {
		t.Error("SetContracts took both documents and a holder")
	}
	if err := SetContracts(home, p, nil, ""); err == nil {
		t.Error("SetContracts took neither documents nor a holder")
	}

	if err := SetContracts(home, p, nil, "design"); err != nil {
		t.Fatal(err)
	}
	if h, err := holderOf(t, home, "code"); err != nil || h.ID() != "design" || !h.Linked {
		t.Errorf("after the link, code's holder = %+v, %v; want design", h, err)
	}
	if pr, err := p.Project(); err != nil || pr.ContractsProject != "design" || pr.PlansDir != "docs/specs/" {
		t.Errorf("the profile in memory = %+v, %v; want the link, and its other fields kept", pr, err)
	}

	if err := SetContracts(home, p, DefaultDocs(), ""); err != nil {
		t.Fatal(err)
	}
	h, err := holderOf(t, home, "code")
	if err != nil || h.Linked || len(h.Project.Docs) != 4 {
		t.Errorf("after the mapping, code's holder = %+v, %v; want itself, with the four usual documents", h, err)
	}

	before := p.Doc
	if err := SetContracts(home, p, []Doc{{Role: "architecture", Path: "/etc/passwd"}}, ""); err == nil {
		t.Error("SetContracts wrote a document outside the worktree")
	}
	if again, _ := Load(home, "code"); string(again.Doc) != string(before) || string(p.Doc) != string(before) {
		t.Errorf("a refused mapping changed the profile:\n%s\nwant:\n%s", again.Doc, before)
	}
}
