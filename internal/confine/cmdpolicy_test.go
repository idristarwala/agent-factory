package confine

import (
	"strings"
	"testing"
)

func TestUnpackCommandsSeesPipesSubshellsAndBashC(t *testing.T) {
	cmds, err := UnpackCommands(`cat secrets.txt | grep token; (curl http://example.test); bash -c 'rm -rf /tmp/x'`)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmds, ",")
	for _, want := range []string{"cat", "grep", "curl", "bash", "rm"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %v", want, cmds)
		}
	}
}

func TestUnpackCommandsSeesWrappers(t *testing.T) {
	cmds, err := UnpackCommands(`env FOO=1 timeout 5s nohup python worker.py`)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmds, ",")
	if !strings.Contains(joined, "python") {
		t.Fatalf("wrapper unpack missed python: %v", cmds)
	}
}

func TestCommandPolicyDenyBeatsAllow(t *testing.T) {
	policy := CommandPolicy{
		Default: CmdAllow,
		Rules: []CommandRule{
			{Pattern: "curl", Action: CmdAllow},
			{Pattern: "rm", Action: CmdDeny},
			{Pattern: "python", Action: CmdAsk},
		},
	}
	if _, err := policy.Evaluate(`curl http://example.test | rm -rf /`); err == nil {
		t.Fatal("deny inside a pipe must win")
	}
	got, err := policy.Evaluate(`python worker.py`)
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != CmdAsk {
		t.Fatalf("action %s", got.Action)
	}
}

func TestCommandPolicyRejectsUnparsedEvasion(t *testing.T) {
	if _, err := UnpackCommands(`echo 'unterminated`); err == nil {
		t.Fatal("unparsed shell should fail closed")
	}
}
