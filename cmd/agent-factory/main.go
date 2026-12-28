package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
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
	version = "dev"
	commit  = "none"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, usageText())
		return 0
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(stdout, "agent-factory %s (%s)\n", version, commit)
		return 0
	case "quickstart":
		return runQuickstart(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	case "status":
		return runStatus(stdout, stderr)
	case "explain":
		return runExplain(args[1:], stdout, stderr)
	case "evaluate":
		return runEvaluate(stdout, stderr)
	case "lessons":
		return runLessons(stdout, stderr)
	case "load-domain":
		return runLoadDomain(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %s\nSee agent-factory --help\n", args[0])
		return 2
	}
}

func isHelp(arg string) bool {
	return arg == "help" || arg == "-h" || arg == "--help"
}

func usageText() string {
	return `usage: agent-factory <command> [flags]

commands:
  help, -h, --help     show this help
  version              print version and commit
  quickstart           run the keyless starter demo
  serve                serve the HTTP API and operator UI
  status               print case counts
  explain <id>         explain a stored record
  evaluate             run the offline evaluation harness
  lessons              list stored lessons
  load-domain <dir>    load and validate a declarative domain folder
`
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
	if st, err := os.Stat("examples"); err == nil && st.IsDir() {
		return "examples"
	}
	return ""
}

func openFactory(stderr io.Writer) (*engine.Factory, int) {
	if err := providers.ValidateEnv(); err != nil {
		fmt.Fprintln(stderr, err)
		return nil, 1
	}
	f, err := engine.Open(dbPath(), providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, 1
	}
	return f, 0
}

func runQuickstart(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("quickstart", flag.ContinueOnError)
	fs.SetOutput(stderr)
	serve := fs.Bool("serve", false, "serve the UI after the demo")
	addr := fs.String("addr", "127.0.0.1:8765", "listen address when --serve is set")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = os.MkdirAll(".agent-factory", 0o755)
	result, err := quickstart.Run(filepath.Join(".agent-factory", "quickstart.db"), examplesDir())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(result)
	if result["provider"] == "offline" && result["later_answer"] != "split" {
		return 1
	}
	if *serve {
		return runServeAddr(*addr, filepath.Join(".agent-factory", "quickstart.db"), stderr)
	}
	return 0
}

func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8765", "listen address")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return runServeAddr(*addr, dbPath(), stderr)
}

func runServeAddr(addr, db string, stderr io.Writer) int {
	if err := providers.ValidateEnv(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = os.MkdirAll(filepath.Dir(db), 0o755)
	f, err := engine.Open(db, providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer f.Close()
	ui, err := webui.FS()
	if err != nil || !webui.Ready() {
		fmt.Fprintln(stderr, "embedded UI is missing; run make web before building a release binary")
		return 1
	}
	pool := worker.New(f, 4)
	pool.Start(nilContext())
	defer pool.Stop()
	fmt.Fprintf(stderr, "agent-factory serving on http://%s\n", addr)
	if err := api.New(f, ui).Listen(addr); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func runStatus(stdout, stderr io.Writer) int {
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	_ = json.NewEncoder(stdout).Encode(map[string]any{"counts": f.CaseCounts("")})
	return 0
}

func runExplain(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, "usage: agent-factory explain <id>")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(f.Explain(args[0]))
	return 0
}

func runLessons(stdout, stderr io.Writer) int {
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	rows, _ := f.Store.All("lesson")
	_ = json.NewEncoder(stdout).Encode(rows)
	return 0
}

func runLoadDomain(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, "usage: agent-factory load-domain <dir>")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	d, cfg, err := f.LoadDomain(args[0], nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"domain": d, "configuration": cfg})
	return 0
}

func runEvaluate(stdout, stderr io.Writer) int {
	_, _ = eval.Generate(7, "eval-data")
	report, err := eval.RunExperiment(7, "eval-results", 4)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	planted, err := eval.RunPlanted(5, os.TempDir())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = os.MkdirAll("eval-results", 0o755)
	b, _ := json.MarshalIndent(planted, "", "  ")
	_ = os.WriteFile("eval-results/planted.json", b, 0o644)
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"experiment": report, "planted": planted})
	return 0
}
