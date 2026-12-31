package domains

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestTeamStages(t *testing.T) {
	stages, err := TeamStages([]model.SpecialistTemplate{
		{ID: "decide", After: []string{"clean", "check"}}, {ID: "clean"}, {ID: "check", After: []string{"clean"}}, {Role: "price"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, stage := range stages {
		var names []string
		for _, spec := range stage {
			names = append(names, agentName(spec))
		}
		got = append(got, strings.Join(names, "+"))
	}
	if order := strings.Join(got, " > "); order != "clean+price > check > decide" {
		t.Fatalf("order %s", order)
	}
	if _, err := TeamStages([]model.SpecialistTemplate{{ID: "a", After: []string{"b"}}, {ID: "b", After: []string{"a"}}}); err == nil {
		t.Fatal("agents that wait for each other were accepted")
	}
	if _, err := TeamStages([]model.SpecialistTemplate{{ID: "a", After: []string{"ghost"}}}); err == nil {
		t.Fatal("an agent waits for one that does not exist")
	}
}
