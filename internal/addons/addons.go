// Package addons loads and validates versioned declarative tool and check bundles.
package addons

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
	"gopkg.in/yaml.v3"
)

var semver = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// Load reads addon.yaml, addon.yml, or addon.json from a folder.
func Load(dir string) (model.AddonPackage, error) {
	for _, name := range []string{"addon.yaml", "addon.yml", "addon.json"} {
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		return Parse(raw, strings.HasSuffix(name, ".json"))
	}
	return model.AddonPackage{}, fmt.Errorf("addon.yaml or addon.json is required")
}

// Parse decodes and validates an add-on document.
func Parse(raw []byte, jsonDoc bool) (model.AddonPackage, error) {
	var pkg model.AddonPackage
	var err error
	if jsonDoc || json.Valid(raw) && strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		err = json.Unmarshal(raw, &pkg)
	} else {
		err = yaml.Unmarshal(raw, &pkg)
	}
	if err != nil {
		return pkg, err
	}
	return Validate(pkg)
}

// Validate enforces the add-on contract: semver, safe tools, declarative checks, matching digest.
func Validate(pkg model.AddonPackage) (model.AddonPackage, error) {
	pkg.Name = strings.TrimSpace(pkg.Name)
	pkg.Version = strings.TrimSpace(pkg.Version)
	pkg.Description = strings.TrimSpace(pkg.Description)
	if !nameRE.MatchString(pkg.Name) {
		return pkg, fmt.Errorf("addon name must be lowercase letters, digits, or hyphens")
	}
	if !semver.MatchString(pkg.Version) {
		return pkg, fmt.Errorf("addon version must be semver MAJOR.MINOR.PATCH")
	}
	if err := checks.ValidateAll(pkg.Checks); err != nil {
		return pkg, err
	}
	seen := map[string]bool{}
	for i, tool := range pkg.Tools {
		normalized, err := validateTool(tool)
		if err != nil {
			return pkg, fmt.Errorf("tool %d: %w", i, err)
		}
		if seen[normalized.Name] {
			return pkg, fmt.Errorf("duplicate tool %s", normalized.Name)
		}
		seen[normalized.Name] = true
		pkg.Tools[i] = normalized
	}
	digest, err := Digest(pkg)
	if err != nil {
		return pkg, err
	}
	if pkg.Checksum != "" && !strings.EqualFold(pkg.Checksum, digest) && pkg.Checksum != "sha256:"+digest {
		return pkg, fmt.Errorf("addon checksum does not match package digest")
	}
	pkg.Checksum = digest
	return pkg, nil
}

// Digest is the SHA-256 of the canonical package without the checksum field.
func Digest(pkg model.AddonPackage) (string, error) {
	copyPkg := pkg
	copyPkg.Checksum = ""
	return canonical.Hash(copyPkg)
}

// Ref is name@version.
func Ref(name, version string) string {
	return name + "@" + version
}

func validateTool(tool model.AddonTool) (model.AddonTool, error) {
	tool.Name = strings.TrimSpace(tool.Name)
	tool.Kind = strings.ToLower(strings.TrimSpace(tool.Kind))
	tool.URL = strings.TrimSpace(tool.URL)
	tool.Transport = strings.ToLower(strings.TrimSpace(tool.Transport))
	tool.Method = strings.ToUpper(strings.TrimSpace(tool.Method))
	if tool.Name == "" {
		return tool, fmt.Errorf("tool name is required")
	}
	if strings.TrimSpace(tool.Command) != "" || tool.Transport == "stdio" {
		return tool, fmt.Errorf("stdio commands are refused; add-on tools must be HTTP or MCP HTTP")
	}
	if tool.Kind == "" {
		if tool.Transport == "http" || tool.Transport == "streamable-http" {
			tool.Kind = "mcp"
		} else {
			tool.Kind = "http"
		}
	}
	switch tool.Kind {
	case "http", "mcp":
	default:
		return tool, fmt.Errorf("tool kind must be http or mcp")
	}
	if tool.URL == "" {
		return tool, fmt.Errorf("tool url is required")
	}
	if _, err := images.Validate(model.ImageEvidence{URL: tool.URL}); err != nil && !strings.HasPrefix(tool.URL, "https://") {
		return tool, fmt.Errorf("tool url must be https")
	}
	if !strings.HasPrefix(strings.ToLower(tool.URL), "https://") {
		return tool, fmt.Errorf("tool url must be https")
	}
	if strings.Contains(strings.ToLower(tool.URL), "javascript:") {
		return tool, fmt.Errorf("tool url is not allowed")
	}
	if tool.Kind == "http" {
		if tool.Method == "" {
			tool.Method = "POST"
		}
		if tool.Method != "GET" && tool.Method != "POST" {
			return tool, fmt.Errorf("http tools may use GET or POST")
		}
		if !tool.ReadOnly {
			return tool, fmt.Errorf("http add-on tools must be marked read_only")
		}
	}
	if tool.Kind == "mcp" {
		tool.Transport = "http"
		if len(tool.ReadOnlyTools) == 0 && !tool.ReadOnly {
			return tool, fmt.Errorf("mcp add-on tools must declare read_only_tools")
		}
	}
	return tool, nil
}
