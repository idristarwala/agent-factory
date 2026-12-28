import { FormEvent, useEffect, useState } from "react";
import type { AddonPin, DomainView, InstalledAddon } from "./types";

export function AddonsPanel({
  addons,
  pins,
  domains,
  onInstall,
  onReview,
  onPin,
  onRemove,
}: {
  addons: InstalledAddon[];
  pins: AddonPin[];
  domains: DomainView[];
  onInstall: (path: string) => void;
  onReview: (name: string, version: string) => void;
  onPin: (name: string, version: string, domainId: string) => void;
  onRemove: (name: string, version: string, domainId?: string) => void;
}) {
  const [path, setPath] = useState("examples/addons/price-checks");
  const [domainId, setDomainId] = useState(domains[0]?.id ? String(domains[0].id) : "");
  useEffect(() => {
    if (!domainId && domains[0]?.id) {
      setDomainId(String(domains[0].id));
    }
  }, [domainId, domains]);

  function submit(event: FormEvent) {
    event.preventDefault();
    if (path.trim()) {
      onInstall(path.trim());
    }
  }

  return (
    <section aria-label="Add-on management">
      <h2>Add-ons</h2>
      <p>Install a versioned tools-and-checks package, review it, then pin it to a domain.</p>
      <form onSubmit={submit}>
        <label>
          Add-on folder
          <input value={path} onChange={(event) => setPath(event.target.value)} />
        </label>
        <button type="submit">Install add-on</button>
      </form>
      {addons.length === 0 && <p>No add-ons are installed.</p>}
      {addons.map((addon) => {
        const name = String(addon.name ?? "");
        const version = String(addon.version ?? "");
        const pinned = pins.filter((pin) => pin.addon_name === name && pin.version === version);
        return (
          <article className="card" key={`${name}@${version}`}>
            <h3>
              {name}@{version}
            </h3>
            <p>{addon.description || "No description"}</p>
            <p>Checksum: {addon.checksum}</p>
            <p>Reviewed: {addon.reviewed ? "yes" : "not yet"}</p>
            <p>Checks: {(addon.package?.checks ?? []).map((check) => String(check.id ?? check.name ?? "")).join(", ") || "none"}</p>
            <p>Tools: {(addon.package?.tools ?? []).map((tool) => String(tool.name ?? "")).join(", ") || "none"}</p>
            <p>Pinned domains: {pinned.map((pin) => pin.domain_id).join(", ") || "none"}</p>
            <div className="actions">
              <button type="button" onClick={() => onReview(name, version)}>
                Review add-on
              </button>
              <label className="inline">
                Domain
                <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
                  {domains.map((domain) => (
                    <option key={String(domain.id)} value={String(domain.id)}>
                      {String(domain.id)}
                    </option>
                  ))}
                </select>
              </label>
              <button type="button" onClick={() => onPin(name, version, domainId)} disabled={!domainId}>
                Pin to domain
              </button>
              <button type="button" onClick={() => onRemove(name, version, domainId || undefined)}>
                Unpin from domain
              </button>
              <button type="button" onClick={() => onRemove(name, version)}>
                Remove add-on
              </button>
            </div>
          </article>
        );
      })}
    </section>
  );
}
