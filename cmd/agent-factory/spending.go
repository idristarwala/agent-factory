package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/idristarwala/agent-factory/internal/model"
)

const noLimitWarning = "There is no spending limit: nothing stops this domain from spending."

func runSpending(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("spending", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain id")
	limit := fs.Float64("limit", 0, "set a new limit in USD")
	unlimited := fs.Bool("unlimited", false, "have no spending limit")
	asJSON := fs.Bool("json", false, "print the record")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" {
		fmt.Fprintln(stderr, "usage: agent-factory spending --domain ID [--limit USD | --unlimited] [--json]")
		return 2
	}
	change := false
	fs.Visit(func(given *flag.Flag) { change = change || given.Name == "limit" || given.Name == "unlimited" })
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	var spending model.Spending
	owner, err := f.LocalOwner()
	switch {
	case err != nil:
	case change:
		spending, err = f.SetSpending(*domain, owner, *limit, *unlimited)
	default:
		spending, err = f.Spending(*domain)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		writeIndented(stdout, spending)
		return 0
	}
	if spending.Unlimited {
		fmt.Fprintf(stdout, "Spent $%.2f. %s\n", spending.SpentUSD, noLimitWarning)
		return 0
	}
	fmt.Fprintf(stdout, "Spent $%.2f of $%.2f.\n", spending.SpentUSD, spending.LimitUSD)
	return 0
}
