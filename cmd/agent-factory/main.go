package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/eval"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/quickstart"
	"github.com/idristarwala/agent-factory/internal/webui"
	"github.com/idristarwala/agent-factory/internal/worker"
)

var (
	version = "0.2.0"
	commit  = "dev"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: agent-factory <serve|quickstart|version|status|explain|evaluate>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Printf("agent-factory %s (%s)\n", version, commit)
	case "quickstart":
		runQuickstart()
	case "serve":
		runServe()
	case "status":
		runStatus()
	case "explain":
		runExplain()
	case "evaluate":
		runEvaluate()
	case "lessons":
		runLessons()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %s\n", os.Args[1])
		os.Exit(2)
	}
}

func dbPath() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	if v := os.Getenv("AGENT_FACTORY_DB"); v != "" {
		return v
	}
	return filepath.Join(".agent-factory", "factory.db")
}

func examplesDir() string {
	if v := os.Getenv("AGENT_FACTORY_EXAMPLES"); v != "" {
		return v
	}
	return "examples"
}

func runQuickstart() {
	fs := flag.NewFlagSet("quickstart", flag.ExitOnError)
	serve := fs.Bool("serve", false, "serve the UI after the demo")
	addr := fs.String("addr", "127.0.0.1:8765", "listen address when --serve is set")
	_ = fs.Parse(os.Args[2:])
	_ = os.MkdirAll(".agent-factory", 0o755)
	result, err := quickstart.Run(filepath.Join(".agent-factory", "quickstart.db"), examplesDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(result)
	if result["later_answer"] != "split" {
		os.Exit(1)
	}
	if *serve {
		runServeAddr(*addr, filepath.Join(".agent-factory", "quickstart.db"))
	}
}

func runServe() {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8765", "listen address")
	_ = fs.Parse(os.Args[2:])
	runServeAddr(*addr, dbPath())
}

func runServeAddr(addr, db string) {
	_ = os.MkdirAll(filepath.Dir(db), 0o755)
	f, err := engine.Open(db, providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	ui, err := webui.FS()
	if err != nil || !webui.Ready() {
		fmt.Fprintln(os.Stderr, "embedded UI is missing; run make web before building a release binary")
		os.Exit(1)
	}
	pool := worker.New(f, 4)
	pool.Start(nilContext())
	defer pool.Stop()
	fmt.Fprintf(os.Stderr, "agent-factory serving on http://%s\n", addr)
	if err := api.New(f, ui).Listen(addr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runStatus() {
	f, err := engine.Open(dbPath(), providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"counts": f.CaseCounts("")})
}

func runExplain() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: agent-factory explain <id>")
		os.Exit(2)
	}
	f, err := engine.Open(dbPath(), providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(f.Explain(os.Args[2]))
}

func runLessons() {
	f, err := engine.Open(dbPath(), providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	rows, _ := f.Store.All("lesson")
	_ = json.NewEncoder(os.Stdout).Encode(rows)
}

func runEvaluate() {
	_, _ = eval.Generate(7, "eval-data")
	report, err := eval.RunExperiment(7, "eval-results", 4)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	planted, err := eval.RunPlanted(5, os.TempDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.MkdirAll("eval-results", 0o755)
	b, _ := json.MarshalIndent(planted, "", "  ")
	_ = os.WriteFile("eval-results/planted.json", b, 0o644)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"experiment": report, "planted": planted})
}
