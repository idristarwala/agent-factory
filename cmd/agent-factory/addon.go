package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

func runAddon(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, `usage: agent-factory addon <install|list|inspect|review|pin|remove> [flags]

  install --path DIR [--global]
  list
  inspect --name NAME [--version VER]
  review --name NAME --version VER
  pin --domain ID --name NAME --version VER
  remove --name NAME --version VER [--domain ID]
`)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	actor, err := f.LocalOwner()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("addon install", flag.ContinueOnError)
		fs.SetOutput(stderr)
		path := fs.String("path", "", "add-on folder")
		global := fs.Bool("global", false, "mark the install as global")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if strings.TrimSpace(*path) == "" {
			fmt.Fprintln(stderr, "addon install needs --path")
			return 2
		}
		addon, err := f.InstallAddonDir(actor, *path, *global)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(addon)
		return 0
	case "list":
		rows, err := f.ListAddons()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(rows)
		return 0
	case "inspect":
		fs := flag.NewFlagSet("addon inspect", flag.ContinueOnError)
		fs.SetOutput(stderr)
		name := fs.String("name", "", "add-on name")
		version := fs.String("version", "", "add-on version")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		view, err := f.InspectAddon(*name, *version)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(view)
		return 0
	case "review":
		fs := flag.NewFlagSet("addon review", flag.ContinueOnError)
		fs.SetOutput(stderr)
		name := fs.String("name", "", "add-on name")
		version := fs.String("version", "", "add-on version")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		addon, err := f.ReviewAddon(actor, *name, *version)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(addon)
		return 0
	case "pin":
		fs := flag.NewFlagSet("addon pin", flag.ContinueOnError)
		fs.SetOutput(stderr)
		domainID := fs.String("domain", "", "domain id")
		name := fs.String("name", "", "add-on name")
		version := fs.String("version", "", "add-on version")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		pin, err := f.PinAddon(actor, *domainID, *name, *version)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(pin)
		return 0
	case "remove":
		fs := flag.NewFlagSet("addon remove", flag.ContinueOnError)
		fs.SetOutput(stderr)
		domainID := fs.String("domain", "", "domain id to unpin; omit to uninstall")
		name := fs.String("name", "", "add-on name")
		version := fs.String("version", "", "add-on version")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if strings.TrimSpace(*domainID) != "" {
			if err := f.UnpinAddon(actor, *domainID, *name); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			_ = enc.Encode(map[string]any{"ok": true, "domain_id": *domainID, "name": *name})
			return 0
		}
		if err := f.RemoveAddon(actor, *name, *version); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(map[string]any{"ok": true, "name": *name, "version": *version})
		return 0
	default:
		fmt.Fprintf(stderr, "unknown addon command %s\n", args[0])
		return 2
	}
}
