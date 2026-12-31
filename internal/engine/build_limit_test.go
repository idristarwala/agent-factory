package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDefaultBuildLimitUSDReadsTheEnvironment(t *testing.T) {
	t.Setenv(engine.DefaultBuildLimitEnv, "")
	limit, err := engine.DefaultBuildLimitUSD()
	if err != nil || limit != 25 {
		t.Fatalf("unset default: %v %v", limit, err)
	}
	t.Setenv(engine.DefaultBuildLimitEnv, "40")
	limit, err = engine.DefaultBuildLimitUSD()
	if err != nil || limit != 40 {
		t.Fatalf("configured default: %v %v", limit, err)
	}
	for _, raw := range []string{"0", "-3", "nope", "Inf"} {
		t.Setenv(engine.DefaultBuildLimitEnv, raw)
		if _, err := engine.DefaultBuildLimitUSD(); err == nil || !strings.Contains(err.Error(), engine.DefaultBuildLimitEnv) {
			t.Fatalf("%q should be refused: %v", raw, err)
		}
	}
}

func TestABuildUsesItsSpendingLimit(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 40})
	if err != nil {
		t.Fatal(err)
	}
	if build.SpendingLimit != 40 {
		t.Fatalf("build record limit %v", build.SpendingLimit)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if d.SpendingLimit != 40 {
		t.Fatalf("domain limit %v", d.SpendingLimit)
	}
}

func TestABuildWithoutALimitUsesTheFactoryDefault(t *testing.T) {
	t.Setenv(engine.DefaultBuildLimitEnv, "12.5")
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.SpendingLimit != 12.5 {
		t.Fatalf("build record limit %v", build.SpendingLimit)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if d.SpendingLimit != 12.5 {
		t.Fatalf("domain limit %v", d.SpendingLimit)
	}
}

func TestABuildRefusesALimitThatIsNotPositive(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}})
	for _, limit := range []float64{-1, -0.5} {
		_, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", SpendingLimit: limit})
		if err == nil || !strings.Contains(err.Error(), "greater than zero") {
			t.Fatalf("limit %v: %v", limit, err)
		}
	}
}

func TestABuildRefusesABadFactoryDefault(t *testing.T) {
	t.Setenv(engine.DefaultBuildLimitEnv, "0")
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}})
	_, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels"})
	if err == nil || !strings.Contains(err.Error(), engine.DefaultBuildLimitEnv) {
		t.Fatalf("bad default: %v", err)
	}
}

func TestAnImproveBuildRecordsTheDomainLimit(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	built, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 30})
	if err != nil {
		t.Fatal(err)
	}
	improved, err := f.ImproveSwarm(context.Background(), built.DomainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if improved.Kind != "improve" || improved.SpendingLimit != 30 {
		t.Fatalf("improve record %+v", improved)
	}
	if improved.Status != model.SwarmBuildReady && improved.Status != model.SwarmBuildFailed {
		t.Fatalf("improve status %s", improved.Status)
	}
}

func TestDefaultBuildTokensReadsTheEnvironment(t *testing.T) {
	t.Setenv(engine.DefaultBuildTokensEnv, "")
	tokens, err := engine.DefaultBuildTokens()
	if err != nil || tokens != 3_000_000 {
		t.Fatalf("unset default: %v %v", tokens, err)
	}
	t.Setenv(engine.DefaultBuildTokensEnv, "4000000")
	tokens, err = engine.DefaultBuildTokens()
	if err != nil || tokens != 4_000_000 {
		t.Fatalf("configured default: %v %v", tokens, err)
	}
	for _, raw := range []string{"0", "-3", "nope", "1.5"} {
		t.Setenv(engine.DefaultBuildTokensEnv, raw)
		if _, err := engine.DefaultBuildTokens(); err == nil || !strings.Contains(err.Error(), engine.DefaultBuildTokensEnv) {
			t.Fatalf("%q should be refused: %v", raw, err)
		}
	}
}

func TestABuildUsesItsTokenLimit(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxTokens: 4_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if build.MaxTokens != 4_000_000 {
		t.Fatalf("build record tokens %v", build.MaxTokens)
	}
}

func TestABuildWithoutATokenLimitUsesTheFactoryDefault(t *testing.T) {
	t.Setenv(engine.DefaultBuildTokensEnv, "3500000")
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.MaxTokens != 3_500_000 {
		t.Fatalf("build record tokens %v", build.MaxTokens)
	}
}

func TestALargerSpendingLimitScalesTheDefaultTokenCap(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 225})
	if err != nil {
		t.Fatal(err)
	}
	if build.MaxTokens != 27_000_000 {
		t.Fatalf("scaled tokens %v", build.MaxTokens)
	}
}

func TestABuildRefusesATokenLimitThatIsNotPositive(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}})
	_, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", MaxTokens: -1})
	if err == nil || !strings.Contains(err.Error(), "greater than zero") {
		t.Fatalf("negative tokens: %v", err)
	}
}

func TestABuildRefusesABadFactoryTokenDefault(t *testing.T) {
	t.Setenv(engine.DefaultBuildTokensEnv, "0")
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}})
	_, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels"})
	if err == nil || !strings.Contains(err.Error(), engine.DefaultBuildTokensEnv) {
		t.Fatalf("bad default: %v", err)
	}
}

func TestALargeBudgetBuildKeepsDesigningPastTheOldTokenCap(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	worse := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 95 up.", 1)
	worse = strings.Replace(worse, `"change":""`, `"change":"raised the limit"`, 1)
	m := &swarmModel{designs: []string{wrong, worse, wrong}, tokens: 80_000, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 225})
	if err != nil {
		t.Fatal(err)
	}
	if build.MaxTokens <= 3_000_000 {
		t.Fatalf("large budget kept the old token cap: %d", build.MaxTokens)
	}
	if build.TotalTokens <= 3_000_000 {
		t.Fatalf("build used %d tokens, want more than the old 3,000,000 cap: %s", build.TotalTokens, build.Reason)
	}
	if len(build.Rounds) < 2 {
		t.Fatalf("large budget stopped after %d designs: %s", len(build.Rounds), build.Reason)
	}
}

func TestABuildReportsTheTokenLimitThatStoppedIt(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	worse := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 95 up.", 1)
	m := &swarmModel{designs: []string{wrong, worse, wrong}, tokens: 80_000, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 225, MaxTokens: 3_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(build.Reason, "token limit") {
		t.Fatalf("reason %q does not name the token limit", build.Reason)
	}
	if strings.Contains(build.Reason, "spending limit") {
		t.Fatalf("token stop was reported as a spending stop: %s", build.Reason)
	}
}
