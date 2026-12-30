package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/idristarwala/agent-factory/internal/worker"
)

func runWorker(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	concurrency := fs.Int("concurrency", 0, "worker pool size (default AGENT_FACTORY_WORKERS or 4)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	n := *concurrency
	if n <= 0 {
		n = workerCount(false)
	}
	if n <= 0 {
		n = 1
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool := worker.New(f, n)
	pool.Start(sigCtx)
	fmt.Fprintf(stderr, "agent-factory worker started with concurrency %d\n", n)
	<-sigCtx.Done()
	pool.Stop()
	return 0
}

func runQueue(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: agent-factory queue list|retry|dlq")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("queue list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		status := fs.String("status", "", "ready, leased, dead, or done")
		limit := fs.Int("limit", 100, "maximum rows")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		items, err := f.Store.ListWorkQueue(*status, *limit, 0)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"items": items, "status": *status})
		return 0
	case "dlq":
		items, err := f.Store.ListWorkQueue("dead", 100, 0)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"items": items, "status": "dead"})
		return 0
	case "retry":
		fs := flag.NewFlagSet("queue retry", flag.ContinueOnError)
		fs.SetOutput(stderr)
		id := fs.String("id", "", "dead-letter work id")
		allDead := fs.Bool("all-dead", false, "retry every dead-lettered job")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *allDead {
			items, err := f.Store.ListWorkQueue("dead", 1000, 0)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			retried := []string{}
			for _, item := range items {
				if err := f.Store.RetryDeadWork(item.ID); err != nil {
					fmt.Fprintln(stderr, err)
					return 1
				}
				retried = append(retried, item.ID)
			}
			_ = json.NewEncoder(stdout).Encode(map[string]any{"retried": retried})
			return 0
		}
		if strings.TrimSpace(*id) == "" {
			fmt.Fprintln(stderr, "usage: agent-factory queue retry --id ID|--all-dead")
			return 2
		}
		if err := f.Store.RetryDeadWork(*id); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"retried": []string{*id}})
		return 0
	default:
		fmt.Fprintln(stderr, "usage: agent-factory queue list|retry|dlq")
		return 2
	}
}
