package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/addons"
	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/supply"
)

func (f *Factory) requireAddonAuthority(actorID, domainID string) error {
	if actorID == "" {
		return nil
	}
	person, err := f.person(actorID)
	if err != nil {
		return f.refuse("addon", "unknown actor")
	}
	if contains(person.Authorities, "owner") || contains(person.Authorities, "policy") {
		return nil
	}
	if domainID != "" {
		d, err := f.getDomain(domainID)
		if err == nil && (hasAuthority(person, d, "policy") || hasAuthority(person, d, "decide")) {
			if hasAuthority(person, d, "policy") {
				return nil
			}
		}
	}
	return f.refuse("addon", "only an owner or policy actor can manage add-ons")
}

func (f *Factory) InstallAddon(actorID string, pkg model.AddonPackage, global bool) (model.InstalledAddon, error) {
	if err := f.requireAddonAuthority(actorID, ""); err != nil {
		return model.InstalledAddon{}, err
	}
	if err := supply.VerifyInline(); err != nil {
		return model.InstalledAddon{}, f.refuse("addon", err.Error())
	}
	raw, _ := json.Marshal(pkg)
	if hits := supply.ScanSecretText("addon.json", string(raw)); len(hits) > 0 {
		return model.InstalledAddon{}, f.refuse("addon", "package contains secrets and cannot be installed")
	}
	return f.storeAddon(actorID, pkg, global)
}

func (f *Factory) storeAddon(actorID string, pkg model.AddonPackage, global bool) (model.InstalledAddon, error) {
	validated, err := addons.Validate(pkg)
	if err != nil {
		return model.InstalledAddon{}, f.refuse("addon", err.Error())
	}
	if existing, _ := f.Store.GetAddon(validated.Name, validated.Version); existing != nil {
		return *existing, nil
	}
	rec := model.InstalledAddon{
		ID: ids.New("addon"), Name: validated.Name, Version: validated.Version, Description: validated.Description,
		Checksum: validated.Checksum, Package: validated, InstalledBy: actorID, InstalledAt: f.Clock.NowISO(), Global: global,
	}
	if err := f.Store.PutAddon(rec); err != nil {
		return rec, err
	}
	f.event("addon_install", map[string]any{"name": rec.Name, "version": rec.Version, "checksum": rec.Checksum, "actor_id": actorID})
	return rec, nil
}

func (f *Factory) InstallAddonDir(actorID, dir string, global bool) (model.InstalledAddon, error) {
	pkg, err := addons.Load(dir)
	if err != nil {
		return model.InstalledAddon{}, err
	}
	if err := supply.VerifyDir(dir, pkg.Checksum); err != nil {
		return model.InstalledAddon{}, f.refuse("addon", err.Error())
	}
	if err := supply.RefuseSecrets(dir); err != nil {
		return model.InstalledAddon{}, f.refuse("addon", err.Error())
	}
	if err := f.requireAddonAuthority(actorID, ""); err != nil {
		return model.InstalledAddon{}, err
	}
	return f.storeAddon(actorID, pkg, global)
}

func (f *Factory) ListAddons() ([]model.InstalledAddon, error) {
	return f.Store.ListAddons()
}

func (f *Factory) InspectAddon(name, version string) (map[string]any, error) {
	if version == "" {
		all, listErr := f.Store.ListAddons()
		if listErr != nil {
			return nil, listErr
		}
		for i := range all {
			if all[i].Name == name {
				version = all[i].Version
			}
		}
	}
	addon, err := f.Store.GetAddon(name, version)
	if err != nil {
		return nil, err
	}
	if addon == nil {
		return nil, f.refuse("addon", "unknown add-on "+addons.Ref(name, version))
	}
	pins, _ := f.Store.ListAddonPins("")
	used := []model.AddonPin{}
	for _, pin := range pins {
		if pin.AddonName == name && pin.Version == version {
			used = append(used, pin)
		}
	}
	return map[string]any{"addon": addon, "pins": used, "checks": addon.Package.Checks, "tools": addon.Package.Tools}, nil
}

func (f *Factory) ReviewAddon(actorID, name, version string) (model.InstalledAddon, error) {
	if err := f.requireAddonAuthority(actorID, ""); err != nil {
		return model.InstalledAddon{}, err
	}
	addon, err := f.Store.GetAddon(name, version)
	if err != nil || addon == nil {
		return model.InstalledAddon{}, f.refuse("addon", "unknown add-on "+addons.Ref(name, version))
	}
	addon.Reviewed = true
	addon.ReviewedBy = actorID
	if err := f.Store.PutAddon(*addon); err != nil {
		return *addon, err
	}
	f.event("addon_review", map[string]any{"name": name, "version": version, "actor_id": actorID})
	return *addon, nil
}

func (f *Factory) PinAddon(actorID, domainID, name, version string) (model.AddonPin, error) {
	if err := f.requireAddonAuthority(actorID, domainID); err != nil {
		return model.AddonPin{}, err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.AddonPin{}, err
	}
	addon, err := f.Store.GetAddon(name, version)
	if err != nil || addon == nil {
		return model.AddonPin{}, f.refuse("addon", "unknown add-on "+addons.Ref(name, version))
	}
	if !addon.Reviewed {
		return model.AddonPin{}, f.refuse("addon", "review the add-on before pinning it")
	}
	pin := model.AddonPin{
		ID: ids.New("apin"), DomainID: domainID, AddonName: name, Version: version,
		PinnedBy: actorID, PinnedAt: f.Clock.NowISO(),
	}
	if err := f.Store.PutAddonPin(pin); err != nil {
		return pin, err
	}
	if err := f.refreshDomainRuntime(d); err != nil {
		return pin, err
	}
	f.event("addon_pin", map[string]any{"domain_id": domainID, "addon": addons.Ref(name, version), "actor_id": actorID})
	return pin, nil
}

func (f *Factory) UnpinAddon(actorID, domainID, name string) error {
	if err := f.requireAddonAuthority(actorID, domainID); err != nil {
		return err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	if err := f.Store.DeleteAddonPin(domainID, name); err != nil {
		return err
	}
	if err := f.refreshDomainRuntime(d); err != nil {
		return err
	}
	f.event("addon_unpin", map[string]any{"domain_id": domainID, "addon": name, "actor_id": actorID})
	return nil
}

func (f *Factory) RemoveAddon(actorID, name, version string) error {
	if err := f.requireAddonAuthority(actorID, ""); err != nil {
		return err
	}
	n, err := f.Store.AddonPinCount(name, version)
	if err != nil {
		return err
	}
	if n > 0 {
		return f.refuse("addon", "unpin the add-on from every domain before removing it")
	}
	if err := f.Store.DeleteAddon(name, version); err != nil {
		return err
	}
	f.event("addon_remove", map[string]any{"addon": addons.Ref(name, version), "actor_id": actorID})
	return nil
}

func (f *Factory) refreshDomainRuntime(d model.Domain) error {
	runtime, err := f.runtimeDomain(d)
	if err != nil {
		return err
	}
	d.PinnedAddons = runtime.PinnedAddons
	if err := f.save("domain", d.ID, d); err != nil {
		return err
	}
	var parent *model.Configuration
	if d.CurrentConfigurationID != "" {
		if cfg, cfgErr := f.getConfig(d.CurrentConfigurationID); cfgErr == nil {
			parent = &cfg
		}
	}
	cfg := f.newConfiguration(runtime, parent, dActiveLessons(parent))
	d.CurrentConfigurationID = cfg.ID
	if err := f.save("configuration", cfg.ID, cfg); err != nil {
		return err
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return err
	}
	f.mcpMu.Lock()
	if sess := f.mcpSess[f.mapKey(d.ID)]; sess != nil {
		for _, client := range sess.clients {
			_ = client.Close()
		}
		delete(f.mcpSess, f.mapKey(d.ID))
	}
	f.mcpMu.Unlock()
	return f.connectDomainMCP(runtime)
}

func dActiveLessons(cfg *model.Configuration) []string {
	if cfg == nil {
		return nil
	}
	return append([]string{}, cfg.ActiveLessonIDs...)
}

func (f *Factory) runtimeDomain(d model.Domain) (model.Domain, error) {
	pins, err := f.Store.ListAddonPins(d.ID)
	if err != nil {
		return d, err
	}
	out := d
	out.Checks = append([]map[string]any{}, d.Checks...)
	out.MCP = append([]model.MCPServer{}, d.MCP...)
	out.ReadOnlyTools = append([]string{}, d.ReadOnlyTools...)
	out.PinnedAddons = nil
	baseChecks := map[string]bool{}
	for _, raw := range d.Checks {
		if name := checks.CheckName(raw); name != "" {
			baseChecks[name] = true
		}
	}
	for _, pin := range pins {
		addon, err := f.Store.GetAddon(pin.AddonName, pin.Version)
		if err != nil || addon == nil {
			continue
		}
		out.PinnedAddons = append(out.PinnedAddons, addons.Ref(addon.Name, addon.Version))
		for _, chk := range addon.Package.Checks {
			name := checks.CheckName(chk)
			if name == "" || baseChecks[name] {
				continue
			}
			out.Checks = append(out.Checks, chk)
			baseChecks[name] = true
		}
		for _, tool := range addon.Package.Tools {
			if tool.Kind == "mcp" {
				out.MCP = append(out.MCP, model.MCPServer{
					Name: addon.Name + "-" + tool.Name, Transport: "http", URL: tool.URL,
					ReadOnlyTools: append([]string{}, tool.ReadOnlyTools...),
				})
				out.ReadOnlyTools = append(out.ReadOnlyTools, tool.ReadOnlyTools...)
			}
			if tool.Kind == "http" && tool.ReadOnly {
				out.ReadOnlyTools = append(out.ReadOnlyTools, tool.Name)
			}
		}
	}
	return out, nil
}

func (f *Factory) pinnedHTTPTools(d model.Domain) []registeredTool {
	pins, _ := f.Store.ListAddonPins(d.ID)
	var out []registeredTool
	for _, pin := range pins {
		addon, err := f.Store.GetAddon(pin.AddonName, pin.Version)
		if err != nil || addon == nil {
			continue
		}
		for _, tool := range addon.Package.Tools {
			if tool.Kind != "http" {
				continue
			}
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			out = append(out, registeredTool{
				Server: addon.Name, Name: tool.Name, Description: first(tool.Description, tool.Name),
				InputSchema: schema, ReadOnly: tool.ReadOnly,
			})
		}
	}
	return out
}

func (f *Factory) callAddonHTTPTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, error) {
	pins, _ := f.Store.ListAddonPins(d.ID)
	for _, pin := range pins {
		addon, err := f.Store.GetAddon(pin.AddonName, pin.Version)
		if err != nil || addon == nil {
			continue
		}
		for _, tool := range addon.Package.Tools {
			if tool.Name != name || tool.Kind != "http" {
				continue
			}
			if !tool.ReadOnly {
				return nil, f.refuse("tool", "mutating add-on tools are blocked")
			}
			return f.invokeHTTPTool(ctx, tool, args)
		}
	}
	return nil, fmt.Errorf("unknown add-on tool %s", name)
}

func (f *Factory) invokeHTTPTool(ctx context.Context, tool model.AddonTool, args map[string]any) (any, error) {
	method := tool.Method
	if method == "" {
		method = http.MethodPost
	}
	var body io.Reader
	if method != http.MethodGet {
		raw, _ := json.Marshal(args)
		body = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ctx, span := obs.Start(ctx, "addon.http", obs.WithKind(obs.KindClient), obs.WithAttrs("http.request.method", method))
	defer span.End()
	req, err := http.NewRequestWithContext(ctx, method, tool.URL, body)
	if err != nil {
		return nil, err
	}
	obs.InjectRequestBaggage(req)
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.EgressPolicy().Client(15 * time.Second).Do(req)
	if err != nil {
		span.FailErr(err)
		return nil, err
	}
	span.Set("http.response.status_code", resp.StatusCode)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		span.Fail(strconv.Itoa(resp.StatusCode), "the add-on refused the call")
		return nil, fmt.Errorf("add-on tool %s returned %d", tool.Name, resp.StatusCode)
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) == nil {
		return parsed, nil
	}
	return string(raw), nil
}

func mergeAddonMCP(loaded domains.MCPServer) domains.MCPServer {
	loaded.Transport = "http"
	loaded.Command = ""
	loaded.Args = nil
	return loaded
}

func addonRefParts(ref string) (string, string) {
	name, version, ok := strings.Cut(ref, "@")
	if !ok {
		return ref, ""
	}
	return name, version
}

func (f *Factory) pinDeclaredAddons(domainID string, refs []string, actorID string) error {
	for _, ref := range refs {
		name, version := addonRefParts(strings.TrimSpace(ref))
		if name == "" {
			continue
		}
		if version == "" {
			all, listErr := f.Store.ListAddons()
			if listErr != nil {
				return listErr
			}
			for i := range all {
				if all[i].Name == name {
					version = all[i].Version
				}
			}
		}
		addon, err := f.Store.GetAddon(name, version)
		if err != nil {
			return err
		}
		if addon == nil {
			continue
		}
		if !addon.Reviewed {
			return f.refuse("addon", "review the add-on before pinning it")
		}
		pin := model.AddonPin{
			ID: ids.New("apin"), DomainID: domainID, AddonName: addon.Name, Version: addon.Version,
			PinnedBy: actorID, PinnedAt: f.Clock.NowISO(),
		}
		if err := f.Store.PutAddonPin(pin); err != nil {
			return err
		}
	}
	return nil
}
