package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func runRules(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain id")
	add := fs.String("add", "", "a rule you already know, in plain language")
	approve := fs.String("approve", "", "id of a rule to switch on")
	pause := fs.String("pause", "", "id of a rule to pause")
	choose := fs.String("choose", "", "id of the rule that wins a conflict")
	reason := fs.String("reason", "", "why, for --approve or --choose")
	learn := fs.Bool("learn", false, "read new feedback, look for new rules, and test them")
	asJSON := fs.Bool("json", false, "print the full records")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" {
		fmt.Fprintln(stderr, "usage: agent-factory rules --domain ID [--add TEXT | --approve RULE | --pause RULE | --choose RULE | --learn] [--reason TEXT] [--json]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	owner, err := f.LocalOwner()
	switch {
	case err != nil:
	case *add != "":
		_, err = f.SupplyRule(ctx, *domain, owner, *add)
	case *approve != "":
		_, err = f.ApproveRule(*approve, owner, *reason)
	case *pause != "":
		_, err = f.PauseRule(*pause, owner)
	case *choose != "":
		_, err = f.ChooseRule(*choose, owner, *reason)
	case *learn:
		err = learnAndTell(ctx, f, *domain, owner, true, stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return showRules(f, *domain, *asJSON, stdout, stderr)
}

func runFeedback(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("feedback", flag.ContinueOnError)
	fs.SetOutput(stderr)
	caseID := fs.String("case", "", "case the feedback is about")
	words := fs.String("words", "", "what was wrong and why, in plain language")
	answer := fs.String("answer", "", "the right answer")
	asJSON := fs.Bool("json", false, "print the full records")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *caseID == "" || *words == "" || *answer == "" {
		fmt.Fprintln(stderr, "usage: agent-factory feedback --case ID --answer ANSWER --words TEXT [--json]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	owner, err := f.LocalOwner()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fb, err := f.RecordFeedback(owner, *words, nil, *caseID, "", *answer)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stderr, "Feedback:", fb.OutcomeReason+".")
	domain, err := f.CaseDomain(*caseID)
	if err == nil && fb.RuleStatus != "" {
		err = learnAndTell(ctx, f, domain, owner, false, stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return showRules(f, domain, *asJSON, stdout, stderr)
}

func learnAndTell(ctx context.Context, f *engine.Factory, domain, owner string, discover bool, stderr io.Writer) error {
	report, err := f.LearnRules(ctx, domain, owner, discover)
	fmt.Fprintf(stderr, "Learned: %d new, %d switched on, %d waiting, %d paused.\n", len(report.Added), len(report.SwitchedOn), len(report.Waiting), len(report.Paused))
	for _, note := range report.Notes {
		fmt.Fprintln(stderr, "  note:", note)
	}
	return err
}

func showRules(f *engine.Factory, domain string, asJSON bool, stdout, stderr io.Writer) int {
	rules, err := f.ListRules(domain)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if asJSON {
		writeIndented(stdout, rules)
		return 0
	}
	if len(rules) == 0 {
		fmt.Fprintln(stdout, "No rules yet.")
	}
	for _, rule := range rules {
		fmt.Fprintf(stdout, "%s  %s\n  %s. %s.\n", rule.State, rule.Statement, rule.From, impactText(rule.Impact))
		if rule.Why != "" {
			fmt.Fprintf(stdout, "  Why: %s.\n", rule.Why)
		}
		fmt.Fprintf(stdout, "  %s\n", rule.ID)
	}
	return 0
}

func impactText(impact *model.RuleImpact) string {
	if impact == nil || impact.Compared == 0 {
		return "Not measured yet"
	}
	word := map[string]string{
		model.RuleHelpful: "Helps", model.RuleHarmful: "Harms", model.RuleNeutral: "Makes no clear difference",
	}[impact.Verdict]
	if word == "" {
		word = "Too early to tell"
	}
	return fmt.Sprintf("%s: %d of %d settled cases right with it, %d without", word, impact.RightWith, impact.Compared, impact.RightWithout)
}
