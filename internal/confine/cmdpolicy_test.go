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

func TestUnpackCommandsReadsFunctionSubstitutions(t *testing.T) {
	for _, command := range []string{"${ rm x; }", "echo ${| rm x; }"} {
		cmds, err := UnpackCommands(command)
		if err != nil {
			t.Fatalf("%q: %v", command, err)
		}
		found := false
		for _, cmd := range cmds {
			found = found || cmd == "rm"
		}
		if !found {
			t.Fatalf("%q: rm not reported, got %v", command, cmds)
		}
	}
}

func TestCommandPolicyDefaultAppliesOnlyWithoutARule(t *testing.T) {
	rules := []CommandRule{{Pattern: "node", Action: CmdAllow}, {Pattern: "rm", Action: CmdDeny}}
	for _, tc := range []struct{ fallback, command, want string }{
		{CmdDeny, "node server.js", CmdAllow},
		{CmdDeny, "python server.py", CmdDeny},
		{CmdDeny, "node server.js | tee log", CmdDeny},
		{CmdAsk, "node server.js", CmdAllow},
		{CmdAsk, "python server.py", CmdAsk},
		{CmdAsk, "python server.py | rm x", CmdDeny},
		{CmdAllow, "python server.py", CmdAllow},
		{"", "node x | rm y", CmdDeny},
	} {
		got, err := CommandPolicy{Default: tc.fallback, Rules: rules}.Evaluate(tc.command)
		if got.Action != tc.want || (err != nil) != (tc.want == CmdDeny) {
			t.Errorf("default %q, %q: action %q (%s), err %v; want %q", tc.fallback, tc.command, got.Action, got.Reason, err, tc.want)
		}
	}
}

func TestCommandPolicyFindsHiddenCommands(t *testing.T) {
	policy := CommandPolicy{Default: CmdAllow, Rules: []CommandRule{{Pattern: "rm", Action: CmdDeny}}}
	for _, command := range []string{
		`bash -ec 'rm x'`, `bash -lc 'rm x'`, `sh -e -c 'rm x'`, `bash -c -e 'rm x'`,
		`bash -o pipefail -c 'rm x'`, `bash -eo pipefail -c 'rm x'`, `bash --norc -c 'rm x'`,
		`bash -c "bash -ec 'rm x'"`, `env -i A=1 bash -ec 'rm x'`, `timeout -s KILL 5 rm x`,
		`nice -n 5 rm x`, `xargs -I {} rm {}`, `xargs -n 1 rm`, `env -u HOME rm x`,
		`env -S "A=1 rm x"`, `env -S"rm x"`, `sh -c 'exec rm x'`, `eval 'rm x'`, `command rm x`,
		`r\m x`, `'r'"m" x`, `echo "$(rm x)"`,
	} {
		if got, err := policy.Evaluate(command); err == nil {
			t.Errorf("%s was allowed: %+v", command, got)
		} else if len(got.Commands) == 0 || !strings.Contains(got.Reason, "command rm matched") {
			t.Errorf("%s was refused for another reason: %+v", command, got)
		}
	}
}

func TestCommandPolicyDeniesWhatItCannotRead(t *testing.T) {
	policy := CommandPolicy{Default: CmdAllow}
	for _, command := range []string{
		`$CMD x`, `"$CMD" x`, `$(echo rm) x`, "`echo rm` x", `r${EMPTY}m x`, `$'\x72m' x`, `/bin/r? x`, `{rm,x}`,
		`bash -c "$SCRIPT"`, `bash $FLAGS 'rm x'`, `bash -c '$0 x' rm`, `bash -ec 'echo "'`,
		`env $CMD x`, `timeout 5 $CMD`, `eval "$CMD"`, `env -S '${CMD} x'`, `echo ok; $CMD`,
	} {
		if got, err := policy.Evaluate(command); err == nil || got.Action != CmdDeny {
			t.Errorf("%s: action %q, err %v; want deny", command, got.Action, err)
		}
	}
	for _, command := range []string{`node "$FILE" *.js`, `[ -f x ]`, `A="$B" node x`, `bash run.sh`, `env A=1`} {
		if got, err := policy.Evaluate(command); err != nil {
			t.Errorf("%s was denied: %+v", command, got)
		}
	}
}

func TestEvaluateArgsReadsEachArgumentLiterally(t *testing.T) {
	policy := CommandPolicy{Default: CmdAllow, Rules: []CommandRule{{Pattern: "rm", Action: CmdDeny}}}
	for _, args := range [][]string{
		{"bash", "-c", "echo ok && rm x"}, {"bash", "-ec", "cd /tmp\nrm x"}, {"/bin/rm", "x"}, {`C:\tools\rm`, "x"},
		{"env", "A=b c", "rm"}, {"bash", "-c", "$CMD"}, {""}, {},
	} {
		if got, err := policy.EvaluateArgs(args); err == nil {
			t.Errorf("%q was allowed: %+v", args, got)
		}
	}
	for _, args := range [][]string{{"node", "-e", "it's $(rm x); rm"}, {"my tool", "'"}} {
		if got, err := policy.EvaluateArgs(args); err != nil {
			t.Errorf("%q was denied: %+v", args, got)
		}
	}
}
