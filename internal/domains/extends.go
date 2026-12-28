package domains

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxExtendsDepth = 8

// ExtendsRefs is a single base ref or an ordered list of base refs.
type ExtendsRefs []string

func (e *ExtendsRefs) UnmarshalYAML(value *yaml.Node) error {
	if value == nil || value.Tag == "!!null" {
		*e = nil
		return nil
	}
	switch value.Kind {
	case yaml.ScalarNode:
		ref := strings.TrimSpace(value.Value)
		if ref == "" {
			*e = nil
			return nil
		}
		*e = []string{ref}
		return nil
	case yaml.SequenceNode:
		var refs []string
		if err := value.Decode(&refs); err != nil {
			return fmt.Errorf("extends must be a string or a list of strings")
		}
		*e = cleanRefs(refs)
		return nil
	default:
		return fmt.Errorf("extends must be a string or a list of strings")
	}
}

func (e ExtendsRefs) MarshalYAML() (any, error) {
	if len(e) == 0 {
		return nil, nil
	}
	if len(e) == 1 {
		return e[0], nil
	}
	return []string(e), nil
}

func (e *ExtendsRefs) UnmarshalJSON(raw []byte) error {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		*e = nil
		return nil
	}
	if raw[0] == '"' {
		var ref string
		if err := json.Unmarshal(raw, &ref); err != nil {
			return err
		}
		ref = strings.TrimSpace(ref)
		if ref == "" {
			*e = nil
			return nil
		}
		*e = []string{ref}
		return nil
	}
	var refs []string
	if err := json.Unmarshal(raw, &refs); err != nil {
		return fmt.Errorf("extends must be a string or a list of strings")
	}
	*e = cleanRefs(refs)
	return nil
}

func (e ExtendsRefs) MarshalJSON() ([]byte, error) {
	if len(e) == 0 {
		return []byte("null"), nil
	}
	if len(e) == 1 {
		return json.Marshal(e[0])
	}
	return json.Marshal([]string(e))
}

func cleanRefs(refs []string) []string {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref != "" {
			out = append(out, ref)
		}
	}
	return out
}

func bytesTrim(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}

// LoadOptions controls inheritance resolution, remote fetch, and HTTP posture.
type LoadOptions struct {
	FromHTTP   bool
	WriteLock  bool
	Offline    bool
	Fetcher    GitFetcher
	CacheDir   string
	AllowRoot  string
	Remote     *bool
	AllowHosts []string
}

// Provenance records the inheritance chain and prompt composition.
type Provenance struct {
	Chain         []ProvenanceLayer `json:"chain"`
	SkillSections []SkillSection    `json:"skill_sections,omitempty"`
	RolePrompts   []SkillSection    `json:"role_prompts,omitempty"`
}

// ProvenanceLayer is one pack that contributed to the effective domain.
type ProvenanceLayer struct {
	Ref     string `json:"ref,omitempty"`
	Dir     string `json:"dir,omitempty"`
	ID      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`
	Hash    string `json:"hash,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Digest  string `json:"digest,omitempty"`
	Depth   int    `json:"depth"`
	Remote  bool   `json:"remote,omitempty"`
}

// SkillSection records which pack contributed a prompt fragment.
type SkillSection struct {
	Source string `json:"source"`
	Ref    string `json:"ref,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Role   string `json:"role,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

// Resolved is the effective domain pack after inheritance.
type Resolved struct {
	Domain     *Domain        `json:"domain"`
	Manifest   map[string]any `json:"manifest"`
	Skill      string         `json:"skill"`
	Provenance Provenance     `json:"provenance"`
}

type resolveState struct {
	opts      LoadOptions
	root      string
	stack     []string
	lock      *Lockfile
	lockDir   string
	lockDirty bool
	layers    []ProvenanceLayer
}

// Resolve loads a domain folder and returns the effective merged pack.
func Resolve(dir string) (*Resolved, error) {
	return ResolveWith(dir, LoadOptions{WriteLock: true})
}

// ResolveWith loads a domain folder with explicit inheritance options.
func ResolveWith(dir string, opts LoadOptions) (*Resolved, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("domain path %s is not a folder", dir)
	}
	pack, err := readPack(abs)
	if err != nil {
		return nil, err
	}
	if len(pack.Domain.Extends) == 0 {
		loaded, err := loadStandalone(pack)
		if err != nil {
			return nil, err
		}
		return &Resolved{
			Domain:   loaded,
			Manifest: pack.Raw,
			Skill:    loaded.Skill,
			Provenance: Provenance{Chain: []ProvenanceLayer{{
				Dir: abs, ID: loaded.ID, Version: loaded.Version, Hash: loaded.Hash, Depth: 0,
			}}},
		}, nil
	}
	root := opts.AllowRoot
	if root == "" {
		root = defaultAllowRoot(abs)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	st := &resolveState{opts: opts, root: root, lockDir: abs}
	lock, err := readLockfile(abs)
	if err != nil {
		return nil, err
	}
	st.lock = lock
	merged, err := st.resolveDir(abs, "", 0)
	if err != nil {
		return nil, err
	}
	if st.lockDirty && opts.WriteLock && !opts.FromHTTP {
		if err := writeLockfile(abs, st.lock); err != nil {
			return nil, err
		}
	}
	loaded, err := materialize(merged)
	if err != nil {
		return nil, err
	}
	loaded.Dir = abs
	loaded.Provenance = &merged.Provenance
	return &Resolved{Domain: loaded, Manifest: merged.Raw, Skill: loaded.Skill, Provenance: merged.Provenance}, nil
}

func defaultAllowRoot(domainDir string) string {
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_EXTENDS_ROOT")); v != "" {
		return v
	}
	return filepath.Dir(domainDir)
}

type mergedPack struct {
	Raw        map[string]any
	Skill      string
	SkillParts []skillPart
	Prompts    map[string][]skillPart
	Schema     map[string]any
	HasSchema  bool
	Policies   map[string]any
	HashParts  []string
	Provenance Provenance
	Dir        string
}

type skillPart struct {
	Source string
	Ref    string
	Mode   string
	Text   string
	Role   string
}

func (st *resolveState) resolveDir(dir, ref string, depth int) (*mergedPack, error) {
	if depth > maxExtendsDepth {
		return nil, fmt.Errorf("extends chain exceeds max depth %d at %s", maxExtendsDepth, dir)
	}
	real, err := realPath(dir)
	if err != nil {
		return nil, fmt.Errorf("extends base %s: %w", dir, err)
	}
	for _, seen := range st.stack {
		if seen == real {
			return nil, fmt.Errorf("extends cycle detected: %s", strings.Join(append(st.stack, real), " -> "))
		}
	}
	st.stack = append(st.stack, real)
	defer func() { st.stack = st.stack[:len(st.stack)-1] }()

	pack, err := readPack(real)
	if err != nil {
		return nil, err
	}
	var bases []*mergedPack
	for _, baseRef := range pack.Domain.Extends {
		base, err := st.resolveRef(real, baseRef, depth+1)
		if err != nil {
			return nil, err
		}
		bases = append(bases, base)
	}
	merged := &mergedPack{Dir: real, Raw: map[string]any{}, Prompts: map[string][]skillPart{}}
	for _, base := range bases {
		merged = mergePacks(merged, base)
	}
	self := packToMerged(pack, ref)
	if len(bases) == 0 {
		merged = self
	} else {
		merged = mergePacks(merged, self)
	}
	layer := ProvenanceLayer{
		Ref: ref, Dir: real, ID: pack.Domain.ID, Version: pack.Domain.Version, Hash: pack.Hash, Depth: depth,
	}
	merged.Provenance.Chain = append(append([]ProvenanceLayer{}, merged.Provenance.Chain...), layer)
	st.layers = append(st.layers, layer)
	return merged, nil
}

func (st *resolveState) resolveRef(fromDir, ref string, depth int) (*mergedPack, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("extends ref is empty")
	}
	if isGitRef(ref) {
		return st.resolveGit(fromDir, ref, depth)
	}
	if strings.Contains(ref, "://") || strings.HasPrefix(ref, "git+") {
		return nil, fmt.Errorf("extends ref %q is not a local path or git+https URL", ref)
	}
	target, err := resolveLocalRef(fromDir, ref, st.root)
	if err != nil {
		return nil, err
	}
	return st.resolveDir(target, ref, depth)
}

func resolveLocalRef(fromDir, ref, root string) (string, error) {
	if strings.ContainsAny(ref, "\x00\n\r") {
		return "", fmt.Errorf("extends ref %q contains illegal characters", ref)
	}
	if hasShellMeta(ref) {
		return "", fmt.Errorf("extends ref %q contains shell metacharacters", ref)
	}
	var candidate string
	if filepath.IsAbs(ref) {
		candidate = filepath.Clean(ref)
	} else {
		candidate = filepath.Clean(filepath.Join(fromDir, ref))
	}
	real, err := realPath(candidate)
	if err != nil {
		return "", fmt.Errorf("extends base %q was not found relative to %s", ref, fromDir)
	}
	if err := withinRoot(real, root); err != nil {
		return "", fmt.Errorf("extends ref %q escapes the allowed root %s: %w", ref, root, err)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("extends base %q is not a domain folder", ref)
	}
	return real, nil
}

func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

func canonicalPath(path string) (string, error) {
	resolved, err := realPath(path)
	if err != nil {
		resolved, err = filepath.Abs(path)
		if err != nil {
			return "", err
		}
	}
	if runtime.GOOS == "windows" {
		resolved = strings.ToLower(resolved)
	}
	return resolved, nil
}

func withinRoot(path, root string) error {
	pathReal, err := canonicalPath(path)
	if err != nil {
		return err
	}
	rootReal, err := canonicalPath(root)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(rootReal, pathReal)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("path %s is outside %s", path, rootReal)
	}
	return nil
}

func hasShellMeta(s string) bool {
	// Backslash is a Windows path separator, so local extends refs may contain it.
	return strings.ContainsAny(s, "|&;<>()$`\"'\n\r\t")
}

func isGitRef(ref string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(ref)), "git+")
}
