package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/idristarwala/agent-factory/internal/model"
)

func runPastAnswers(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("past-answers", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain id")
	restore := fs.String("restore", "", "case whose past answer you put back")
	accept := fs.String("accept", "", "case whose suggested answer is right")
	set := fs.String("set", "", "case you answer yourself, with --answer")
	answer := fs.String("answer", "", "the right answer, for --set; JSON when it has fields")
	asJSON := fs.Bool("json", false, "print the full records")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" {
		fmt.Fprintln(stderr, "usage: agent-factory past-answers --domain ID [--restore CASE | --accept CASE | --set CASE --answer ANSWER] [--json]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	owner, err := f.LocalOwner()
	var given any = *answer
	var parsed any
	if json.Unmarshal([]byte(*answer), &parsed) == nil {
		if _, fields := parsed.(map[string]any); fields {
			given = parsed
		}
	}
	switch {
	case err != nil:
	case *restore != "":
		_, err = f.SettlePastAnswer(*domain, *restore, owner, "restore", nil)
	case *accept != "":
		_, err = f.SettlePastAnswer(*domain, *accept, owner, "accept", nil)
	case *set != "":
		_, err = f.SettlePastAnswer(*domain, *set, owner, "set", given)
	}
	var checks []model.AnswerCheck
	if err == nil {
		checks, err = f.PastAnswers(*domain)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		writeIndented(stdout, checks)
		return 0
	}
	if len(checks) == 0 {
		fmt.Fprintln(stdout, "No past answer was questioned.")
	}
	for _, check := range checks {
		fmt.Fprintf(stdout, "%s  %s: given %s, suggested %s\n", check.Status, check.CaseID, answerText(check.Recorded), answerText(check.Suggested))
		if check.Answer != nil {
			fmt.Fprintf(stdout, "  In use: %s, decided by %s.\n", answerText(check.Answer), check.DecidedBy)
		} else {
			fmt.Fprintln(stdout, "  Left out until someone settles it.")
		}
		fmt.Fprintf(stdout, "  Why: %s\n", check.Reason)
	}
	return 0
}

func answerText(answer any) string {
	if text, ok := answer.(string); ok {
		return text
	}
	raw, _ := json.Marshal(answer)
	return string(raw)
}
