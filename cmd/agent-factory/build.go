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

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
)

type textList []string

func (l *textList) String() string { return strings.Join(*l, "; ") }

func (l *textList) Set(value string) error {
	*l = append(*l, value)
	return nil
}

func runBuild(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	goal := fs.String("goal", "", "what the agents should achieve, in plain language")
	cases := fs.String("cases", "", "past cases with the answer a person gave: CSV, JSON, or JSONL")
	answer := fs.String("answer", "", "column in the past cases that holds the answer")
	domain := fs.String("domain", "", "name for the new domain")
	rounds := fs.Int("rounds", 0, "designs the steward may try, default 3")
	agents := fs.Int("max-agents", 0, "most agents the steward may create, default 4")
	teamLimits := fs.String("team-limits", "", "limits for the team, such as agents=6,turns=10,tokens=300000,model_tiers=worker|steward; default AGENT_FACTORY_TEAM_LIMITS")
	minSkill := fs.Float64("min-skill", 0, "how much lower a numeric design's error must be than repeating today's value, default 0.10")
	timeField := fs.String("time-field", "", "column that says when a past case happened; without it, names such as timestamp and date are tried")
	splitBy := fs.String("split-by", "", "column, such as store_id, whose values may not be both in practice and among the held-back cases")
	limit := fs.Float64("spending-limit", 0, "USD the build and the new domain may spend; default AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD or 25")
	tokens := fs.Int("max-tokens", 0, "tokens the build may use; default AGENT_FACTORY_DEFAULT_BUILD_TOKENS or 3000000, scaled up when the spending limit is above the factory default")
	ask := fs.Bool("ask-me", false, "a person settles past answers that look wrong and approves rules; without it, agents do")
	unlimited := fs.Bool("unlimited", false, "have no spending limit")
	asJSON := fs.Bool("json", false, "print the full build record")
	resume := fs.String("resume", "", "continue this build from its saved progress")
	mode := fs.String("mode", "", "investigation builds a discovery swarm from a goal and datasets")
	datasets := fs.String("datasets", "", "named dataset tables as JSON for an investigation build")
	var rules, replies textList
	fs.Var(&rules, "rule", "a rule you already know; repeat for more")
	fs.Var(&replies, "reply", "\"question=answer\" for a question the steward asked; repeat for more")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*resume) == "" && strings.TrimSpace(*goal) == "" {
		fmt.Fprintln(stderr, "usage: agent-factory build --goal TEXT [--cases FILE] [--answer COLUMN] [--rule TEXT] [--min-skill N] [--time-field COLUMN] [--split-by COLUMN] [--spending-limit USD | --unlimited] [--max-tokens N] [--team-limits LIST] [--ask-me] [--json]")
		fmt.Fprintln(stderr, "       agent-factory build --resume BUILD_ID --spending-limit USD [--json]")
		return 2
	}
	limitSet, tokensSet := false, false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "spending-limit" {
			limitSet = true
		}
		if f.Name == "max-tokens" {
			tokensSet = true
		}
	})
	if limitSet {
		if err := engine.CheckBuildSpendingLimit(*limit); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if tokensSet {
		if err := engine.CheckBuildTokenLimit(*tokens); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	team, err := engine.ParseTeamLimits(*teamLimits)
	if err != nil {
		fmt.Fprintln(stderr, "--team-limits:", err)
		return 2
	}
	in := engine.BuildSwarmInput{Goal: *goal, Rules: rules, DomainID: *domain, ActorID: "local", MaxRounds: *rounds, MaxAgents: *agents, Team: team, MaxTokens: *tokens, MinSkill: *minSkill, TimeField: *timeField, SplitBy: *splitBy, SpendingLimit: *limit, UnlimitedSpending: *unlimited, Mode: *mode}
	if strings.TrimSpace(*datasets) != "" {
		raw, err := os.ReadFile(*datasets)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		var tables map[string][]map[string]any
		if err := json.Unmarshal(raw, &tables); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		in.Datasets = tables
		if in.Mode == "" {
			in.Mode = "investigation"
		}
	}
	if *unlimited {
		fmt.Fprintln(stderr, noLimitWarning)
	}
	if *ask {
		in.Governance = model.GovernanceHumanGoverned
	}
	for _, reply := range replies {
		question, text, ok := strings.Cut(reply, "=")
		if !ok {
			fmt.Fprintln(stderr, "--reply takes \"question=answer\"")
			return 2
		}
		if in.Answers == nil {
			in.Answers = map[string]string{}
		}
		in.Answers[strings.TrimSpace(question)] = strings.TrimSpace(text)
	}
	if *cases != "" {
		loaded, err := engine.LoadPastCases(*cases, *answer)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		in.Cases = loaded
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var build model.SwarmBuild
	if strings.TrimSpace(*resume) != "" {
		if !limitSet {
			fmt.Fprintln(stderr, "build --resume needs a new --spending-limit higher than what the build already spent")
			return 2
		}
		var ignored []string
		fs.Visit(func(flag *flag.Flag) {
			switch flag.Name {
			case "resume", "spending-limit", "max-tokens", "reply", "json":
			default:
				ignored = append(ignored, "--"+flag.Name)
			}
		})
		if len(ignored) > 0 {
			fmt.Fprintln(stderr, "build --resume does not take "+strings.Join(ignored, ", "))
			return 2
		}
		maxTokens := 0
		if tokensSet {
			maxTokens = *tokens
		}
		build, err = f.ResumeSwarmBuildWith(ctx, strings.TrimSpace(*resume), "local", *limit, maxTokens, in.Answers)
	} else {
		build, err = f.BuildSwarm(ctx, in)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		writeIndented(stdout, build)
	} else {
		printBuild(stdout, build)
	}
	if build.Status == model.SwarmBuildFailed {
		return 1
	}
	return 0
}

func runImprove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("improve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain the steward built")
	asJSON := fs.Bool("json", false, "print the full build record")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" {
		fmt.Fprintln(stderr, "usage: agent-factory improve --domain ID [--json]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	build, err := f.ImproveSwarm(ctx, *domain, "local")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		writeIndented(stdout, build)
	} else {
		fmt.Fprintf(stdout, "%s: %s\n", build.DomainID, build.Reason)
	}
	return 0
}

func printBuild(out io.Writer, build model.SwarmBuild) {
	switch build.Status {
	case model.SwarmBuildNeedsAnswers:
		fmt.Fprintln(out, "The steward needs an answer first. Run build again with --reply \"question=answer\".")
		for _, question := range build.Questions {
			fmt.Fprintln(out, "  ?", question)
		}
		return
	case model.SwarmBuildFailed:
		fmt.Fprintln(out, "No working design:", build.Reason)
		return
	}
	fmt.Fprintf(out, "Built %s in practice mode: nothing it decides leaves the factory.\n", build.DomainID)
	fmt.Fprintf(out, "Result: %s.\n", build.Reason)
	if build.Baseline != nil && build.DesignRate != nil && build.BaselineRate != nil && build.Skill != nil && build.MinSkill != nil {
		design := 100 * (*build.DesignRate)
		baseline := 100 * (*build.BaselineRate)
		skill := 100 * (*build.Skill)
		need := 100 * (*build.MinSkill)
		fmt.Fprintf(out, "Design %.1f%% close, %s %.1f%% close, skill %.1f%% (needs %.1f%%).\n", design, steward.BaselineName(build), baseline, skill, need)
	}
	if build.SpendingLimit > 0 {
		fmt.Fprintf(out, "Spending limit: $%g.\n", build.SpendingLimit)
	}
	if build.UnlimitedSpending {
		fmt.Fprintln(out, noLimitWarning)
	}
	if build.MaxTokens > 0 {
		fmt.Fprintf(out, "Token limit: %d.\n", build.MaxTokens)
	}
	for _, agent := range build.Agents {
		if !build.TeamKept {
			fmt.Fprintf(out, "  designed, not in use: %s\n", agent.ID)
			continue
		}
		fmt.Fprintf(out, "  agent %s: %s\n", agent.ID, agent.Prompt)
	}
	for _, note := range build.Assumptions {
		fmt.Fprintln(out, "  assumed:", note)
	}
	fmt.Fprintf(out, "Next: agent-factory run --domain %s --cases NEW_CASES\n", build.DomainID)
}

func runCases(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain id")
	cases := fs.String("cases", "", "new cases: CSV, JSON, or JSONL")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" || *cases == "" {
		fmt.Fprintln(stderr, "usage: agent-factory run --domain ID --cases FILE")
		return 2
	}
	rows, err := engine.LoadRecords(*cases)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	failed := 0
	for _, row := range rows {
		result, err := f.RunCase(*domain, row)
		if err != nil {
			result.Error = err.Error()
			failed++
		}
		line, _ := json.Marshal(result)
		fmt.Fprintln(stdout, string(line))
	}
	if failed > 0 {
		fmt.Fprintf(stderr, "%d of %d cases failed\n", failed, len(rows))
		return 1
	}
	return 0
}

func writeIndented(out io.Writer, value any) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(value)
}
