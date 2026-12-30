package profile

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
)

// Permissions are what the operator allowed for the project (#332; J1.7,
// J1.8): only the operator writes them, with a setup run's first questions
// or `prodcaptain setup`. A profile with no `permissions` key grants nothing,
// and no agent step is told of them.
type Permissions struct {
	// Downloads lets a run's preparation download tools, packages and
	// dependencies into ProdCaptain's folders for the project.
	Downloads bool `json:"downloads,omitempty"`
	// Uses are the accounts, services and infrastructure the project's
	// checks may use, from Uses.
	Uses []string `json:"uses,omitempty"`
	// Evidence is, for each platform of EvidencePlatforms, where evidence
	// can come from, from EvidenceSources.
	Evidence map[string][]string `json:"evidence,omitempty"`
}

// The permission IDs (#332; J1.8).
const (
	PermDownloads = "downloads"
	// UseRuntime is the project's own VM, for local services such as a
	// database (Lima, ADR-024).
	UseRuntime = "runtime"
	// UseHostedCI is GitHub-hosted CI on the project's repository, with the
	// GitHub account `gh` is signed in to.
	UseHostedCI = "hosted_ci"
	// The sources of evidence for a platform.
	SourceSimulator = "simulator"
	SourceDevice    = "device"
	SourceHostedCI  = "hosted_ci"
	SourcePerson    = "person"
)

// Uses are the accounts, services and infrastructure a project may allow,
// as the profile format checks them.
var Uses = schema.PermissionUses

// EvidencePlatforms are the platforms whose evidence source the operator
// chooses: the mobile ones, whose checks need a simulator or a device
// (ADR-025). Any other platform's evidence is its checks' own results.
var EvidencePlatforms = Platforms

// EvidenceSources are where a platform's evidence can come from.
var EvidenceSources = schema.EvidenceSources

// PermissionIDs are every permission's flat ID, as `prodcaptain setup
// --allow` and `--deny` take it: downloads, each use, and
// <platform>.<source> for each evidence source.
func PermissionIDs() []string {
	ids := append([]string{PermDownloads}, Uses...)
	for _, platform := range EvidencePlatforms {
		for _, source := range EvidenceSources {
			ids = append(ids, platform+"."+source)
		}
	}
	return ids
}

// Allows reports whether the permissions allow the permission id, a flat ID
// of PermissionIDs.
func (pm Permissions) Allows(id string) bool {
	if id == PermDownloads {
		return pm.Downloads
	}
	if platform, source, ok := strings.Cut(id, "."); ok {
		return slices.Contains(pm.Evidence[platform], source)
	}
	return slices.Contains(pm.Uses, id)
}

// Granted are the flat IDs of what the permissions allow, in
// PermissionIDs' order.
func (pm Permissions) Granted() []string {
	var out []string
	for _, id := range PermissionIDs() {
		if pm.Allows(id) {
			out = append(out, id)
		}
	}
	return out
}

// With is the permissions with id allowed or not, in the canonical order;
// an unknown id is an error that lists the known ones.
func (pm Permissions) With(id string, allowed bool) (Permissions, error) {
	if !slices.Contains(PermissionIDs(), id) {
		return pm, fmt.Errorf("unknown permission %q: the permissions are %s", id, strings.Join(PermissionIDs(), ", "))
	}
	granted := pm.Granted()
	granted = slices.DeleteFunc(granted, func(g string) bool { return g == id })
	if allowed {
		granted = append(granted, id)
	}
	return PermissionsOf(granted)
}

// PermissionsOf builds the permissions that allow exactly ids, flat IDs of
// PermissionIDs, in the canonical order; an unknown one is an error.
func PermissionsOf(ids []string) (Permissions, error) {
	known := PermissionIDs()
	for _, id := range ids {
		if !slices.Contains(known, id) {
			return Permissions{}, fmt.Errorf("unknown permission %q: the permissions are %s", id, strings.Join(known, ", "))
		}
	}
	var pm Permissions
	for _, id := range known {
		if !slices.Contains(ids, id) {
			continue
		}
		switch platform, source, ok := strings.Cut(id, "."); {
		case id == PermDownloads:
			pm.Downloads = true
		case ok:
			if pm.Evidence == nil {
				pm.Evidence = map[string][]string{}
			}
			pm.Evidence[platform] = append(pm.Evidence[platform], source)
		default:
			pm.Uses = append(pm.Uses, id)
		}
	}
	return pm, nil
}

// PermissionText says what a permission lets ProdCaptain do, in plain words.
func PermissionText(id string) string {
	switch id {
	case PermDownloads:
		return "ProdCaptain may download tools, packages and dependencies into its own folders for this project."
	case UseRuntime:
		return "The checks may use a virtual machine of the project's own for local services, such as a database (Lima)."
	case UseHostedCI:
		return "ProdCaptain may use GitHub-hosted CI on the project's repository, with the GitHub account gh is signed in to."
	}
	platform, source, _ := strings.Cut(id, ".")
	name := map[string]string{PlatformIOS: "iOS", PlatformAndroid: "Android"}[platform]
	switch source {
	case SourceSimulator:
		if platform == PlatformAndroid {
			return "Evidence for Android may come from an Android emulator on this Mac."
		}
		return "Evidence for iOS may come from an iOS Simulator on this Mac."
	case SourceDevice:
		return "Evidence for " + name + " may come from a real " + name + " device connected to this Mac."
	case SourceHostedCI:
		return "Evidence for " + name + " may come from GitHub-hosted CI."
	case SourcePerson:
		return "Evidence for " + name + " may come from a person, who records the outcome of what no check can confirm."
	}
	return id
}

// Permissions are the profile's permissions: none granted when it has none.
func (p *Profile) Permissions() (Permissions, error) {
	var shape struct {
		Permissions Permissions `json:"permissions"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return Permissions{}, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.Permissions, nil
}

// SetDownloads records the operator's answer to the downloads permission
// (#349; J1.7): only the operator writes it, with `prodcaptain setup`. It
// keeps every other key of the profile and refreshes p.
func SetDownloads(home string, p *Profile, allowed bool) error {
	return SetPermission(home, p, PermDownloads, allowed)
}

// SetPermission records the operator's answer to one permission, a flat ID
// of PermissionIDs (#332; J1.7): it keeps every other permission and every
// other key of the profile, and refreshes p.
func SetPermission(home string, p *Profile, id string, allowed bool) error {
	if !slices.Contains(PermissionIDs(), id) {
		return fmt.Errorf("unknown permission %q: the permissions are %s", id, strings.Join(PermissionIDs(), ", "))
	}
	return writePermissions(home, p, func(cur Permissions) (Permissions, error) { return cur.With(id, allowed) })
}

// SetPermissions records the operator's answers to every permission at
// once, as a setup run's first questions give them (#332; J1.8): the
// profile then allows exactly pm. A profile that allows nothing has no
// `permissions` key.
func SetPermissions(home string, p *Profile, pm Permissions) error {
	return writePermissions(home, p, func(Permissions) (Permissions, error) { return PermissionsOf(pm.Granted()) })
}

// writePermissions rewrites the profile's permissions with change, which
// gets the current ones.
func writePermissions(home string, p *Profile, change func(Permissions) (Permissions, error)) error {
	var written []byte
	err := update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		dec := json.NewDecoder(strings.NewReader(string(old)))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		var cur Permissions
		if raw, ok := doc["permissions"]; ok {
			data, err := json.Marshal(raw)
			if err != nil {
				return nil, fmt.Errorf("profile %s: %w", p.Path, err)
			}
			if err := json.Unmarshal(data, &cur); err != nil {
				return nil, fmt.Errorf("profile %s: permissions: %w", p.Path, err)
			}
		}
		next, err := change(cur)
		if err != nil {
			return nil, err
		}
		perm := map[string]any{}
		if next.Downloads {
			perm["downloads"] = true
		}
		if len(next.Uses) > 0 {
			perm["uses"] = next.Uses
		}
		if len(next.Evidence) > 0 {
			perm["evidence"] = next.Evidence
		}
		if len(perm) == 0 {
			delete(doc, "permissions")
		} else {
			doc["permissions"] = perm
		}
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := schema.Validate(nil, "profile-1", out); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		written = out
		return out, nil
	})
	if err != nil {
		return err
	}
	p.Doc = written
	return nil
}
