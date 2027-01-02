//go:build ignore

// Command engine_shard assigns internal/engine tests to CI shards by recorded
// duration. Unknown tests still run: they receive the mean recorded duration
// and are packed with the rest. Usage:
//
//	go run scripts/engine_shard.go check <shard-count>
//	go run scripts/engine_shard.go check-workflow <linux-shard-count> <windows-shard-count>
//	go run scripts/engine_shard.go regex <shard-index> <shard-count>
//	go run scripts/engine_shard.go summary <shard-count>
//	go run scripts/engine_shard.go run <shard-index> <shard-count>
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const durationFile = "tools/engine_test_durations.txt"

func main() {
	if len(os.Args) < 2 {
		fail("usage: engine_shard check|check-workflow|regex|summary|run ...")
	}
	root, err := repoRoot()
	if err != nil {
		fail(err.Error())
	}
	if err := os.Chdir(root); err != nil {
		fail(err.Error())
	}

	switch os.Args[1] {
	case "check":
		if len(os.Args) != 3 {
			fail("usage: engine_shard check <shard-count>")
		}
		total := mustCount(os.Args[2])
		assign, tests, err := assignment(total)
		if err != nil {
			fail(err.Error())
		}
		if err := verify(assign, tests, total); err != nil {
			fail(err.Error())
		}
		fmt.Printf("engine shards ok: %d tests across %d shards\n", len(tests), total)
	case "check-workflow":
		if len(os.Args) != 4 {
			fail("usage: engine_shard check-workflow <linux-shard-count> <windows-shard-count>")
		}
		linux := mustCount(os.Args[2])
		windows := mustCount(os.Args[3])
		if err := checkWorkflow(".github/workflows/ci.yml", "go-engine", linux); err != nil {
			fail(err.Error())
		}
		if err := checkWorkflow(".github/workflows/windows.yml", "windows-engine", windows); err != nil {
			fail(err.Error())
		}
		fmt.Printf("engine shard workflows ok: Linux lists 0..%d, Windows lists 0..%d\n", linux-1, windows-1)
	case "regex":
		if len(os.Args) != 4 {
			fail("usage: engine_shard regex <shard-index> <shard-count>")
		}
		shard := mustIndex(os.Args[2])
		total := mustCount(os.Args[3])
		if shard >= total {
			fail(fmt.Sprintf("shard %d is outside 0..%d", shard, total-1))
		}
		assign, tests, err := assignment(total)
		if err != nil {
			fail(err.Error())
		}
		if err := verify(assign, tests, total); err != nil {
			fail(err.Error())
		}
		selected := testsFor(assign, shard)
		if len(selected) == 0 {
			fail(fmt.Sprintf("shard %d/%d selected no tests", shard, total))
		}
		fmt.Printf("^(%s)$\n", strings.Join(selected, "|"))
	case "summary":
		if len(os.Args) != 3 {
			fail("usage: engine_shard summary <shard-count>")
		}
		total := mustCount(os.Args[2])
		assign, tests, err := assignment(total)
		if err != nil {
			fail(err.Error())
		}
		if err := verify(assign, tests, total); err != nil {
			fail(err.Error())
		}
		printSummary(assign, tests, total)
	case "run":
		if len(os.Args) != 4 {
			fail("usage: engine_shard run <shard-index> <shard-count>")
		}
		shard := mustIndex(os.Args[2])
		total := mustCount(os.Args[3])
		if shard >= total {
			fail(fmt.Sprintf("shard %d is outside 0..%d", shard, total-1))
		}
		if err := runShard(shard, total); err != nil {
			fail(err.Error())
		}
	default:
		fail("usage: engine_shard check|check-workflow|regex|summary|run ...")
	}
}

func checkWorkflow(path, job string, total int) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	shards, count, err := workflowShardPlan(string(body), job)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if count != total {
		return fmt.Errorf("%s: %s passes shard count %d, want %d", path, job, count, total)
	}
	if err := exactShardList(shards, total); err != nil {
		return fmt.Errorf("%s: %s matrix: %w", path, job, err)
	}
	return nil
}

func workflowShardPlan(text, job string) ([]int, int, error) {
	marker := "\n  " + job + ":\n"
	start := strings.Index(text, marker)
	if start < 0 {
		if strings.HasPrefix(text, "  "+job+":\n") {
			start = 0
		} else {
			return nil, 0, fmt.Errorf("no %s job", job)
		}
	}
	rest := text[start+1:]
	end := len(rest)
	for i, line := range strings.Split(rest, "\n") {
		if i == 0 {
			continue
		}
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			end = strings.Index(rest, "\n"+line)
			break
		}
	}
	block := rest[:end]
	var shards []int
	count := 0
	for _, line := range strings.Split(block, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "shard:") {
			list := strings.TrimSpace(strings.TrimPrefix(trim, "shard:"))
			list = strings.TrimPrefix(list, "[")
			list = strings.TrimSuffix(list, "]")
			if strings.TrimSpace(list) == "" {
				return nil, 0, fmt.Errorf("%s has an empty shard list", job)
			}
			for _, part := range strings.Split(list, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(part))
				if err != nil {
					return nil, 0, fmt.Errorf("%s shard list: %w", job, err)
				}
				shards = append(shards, n)
			}
		}
		if strings.Contains(trim, "scripts/ci_engine_shard.sh") {
			fields := strings.Fields(trim)
			n, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				return nil, 0, fmt.Errorf("%s shard command: %w", job, err)
			}
			count = n
		}
	}
	if len(shards) == 0 {
		return nil, 0, fmt.Errorf("%s has no matrix.shard list", job)
	}
	if count == 0 {
		return nil, 0, fmt.Errorf("%s does not pass a shard count to ci_engine_shard.sh", job)
	}
	return shards, count, nil
}

func exactShardList(shards []int, total int) error {
	if len(shards) != total {
		return fmt.Errorf("lists %d shards, want %d", len(shards), total)
	}
	seen := make([]bool, total)
	for _, s := range shards {
		if s < 0 || s >= total {
			return fmt.Errorf("shard %d is outside 0..%d", s, total-1)
		}
		if seen[s] {
			return fmt.Errorf("shard %d is listed twice", s)
		}
		seen[s] = true
	}
	for s, ok := range seen {
		if !ok {
			return fmt.Errorf("shard %d is missing", s)
		}
	}
	return nil
}

func runShard(shard, total int) error {
	assign, tests, err := assignment(total)
	if err != nil {
		return err
	}
	if err := verify(assign, tests, total); err != nil {
		return err
	}
	printSummary(assign, tests, total)
	selected := testsFor(assign, shard)
	if len(selected) == 0 {
		return fmt.Errorf("shard %d/%d selected no tests", shard, total)
	}
	timeout := os.Getenv("ENGINE_SHARD_TIMEOUT")
	if timeout == "" {
		timeout = "10m"
	}
	if _, err := time.ParseDuration(timeout); err != nil {
		return fmt.Errorf("invalid ENGINE_SHARD_TIMEOUT %q", timeout)
	}
	args := []string{"test", "-timeout", timeout, "./internal/engine", "-count=1", "-run", "^(" + strings.Join(selected, "|") + ")$"}
	if os.Getenv("ENGINE_SHARD_RACE") != "0" {
		args = append([]string{"test", "-race"}, args[1:]...)
	}
	fmt.Printf("engine shard %d/%d: %d of %d tests\n", shard, total, len(selected), len(tests))
	cmd := exec.Command("go", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func printSummary(assign map[string]int, tests []string, total int) {
	durs, fallback, err := loadDurations()
	if err != nil {
		fail(err.Error())
	}
	loads := make([]float64, total)
	counts := make([]int, total)
	unknown := 0
	for _, name := range tests {
		d, ok := durs[name]
		if !ok {
			d = fallback
			unknown++
		}
		loads[assign[name]] += d
		counts[assign[name]]++
	}
	fmt.Printf("engine shard plan: %d tests, %d without a recorded duration, fallback %.3fs\n", len(tests), unknown, fallback)
	for i := 0; i < total; i++ {
		fmt.Printf("shard %d: %d tests, estimated %.1fs\n", i, counts[i], loads[i])
	}
}

func assignment(total int) (map[string]int, []string, error) {
	tests, err := listTests()
	if err != nil {
		return nil, nil, err
	}
	durs, fallback, err := loadDurations()
	if err != nil {
		return nil, nil, err
	}
	type item struct {
		name string
		dur  float64
	}
	items := make([]item, 0, len(tests))
	for _, name := range tests {
		d, ok := durs[name]
		if !ok {
			d = fallback
		}
		items = append(items, item{name: name, dur: d})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].dur != items[j].dur {
			return items[i].dur > items[j].dur
		}
		return items[i].name < items[j].name
	})
	loads := make([]float64, total)
	assign := make(map[string]int, len(items))
	for _, it := range items {
		best := 0
		for s := 1; s < total; s++ {
			if loads[s] < loads[best] {
				best = s
			}
		}
		assign[it.name] = best
		loads[best] += it.dur
	}
	return assign, tests, nil
}

func verify(assign map[string]int, tests []string, total int) error {
	seen := make(map[string]int, len(tests))
	for _, name := range tests {
		shard, ok := assign[name]
		if !ok {
			return fmt.Errorf("%s is not assigned to a shard", name)
		}
		if shard < 0 || shard >= total {
			return fmt.Errorf("%s assigned to invalid shard %d", name, shard)
		}
		seen[name]++
	}
	for name, n := range seen {
		if n != 1 {
			return fmt.Errorf("%s assigned %d times", name, n)
		}
	}
	if len(assign) != len(tests) {
		return fmt.Errorf("assignment has %d names, package lists %d tests", len(assign), len(tests))
	}
	counts := make([]int, total)
	for _, shard := range assign {
		counts[shard]++
	}
	for s, n := range counts {
		if n == 0 {
			return fmt.Errorf("shard %d/%d selected no tests", s, total)
		}
	}
	return nil
}

func testsFor(assign map[string]int, shard int) []string {
	var selected []string
	for name, s := range assign {
		if s == shard {
			selected = append(selected, name)
		}
	}
	sort.Strings(selected)
	return selected
}

func listTests() ([]string, error) {
	args := []string{"test", "./internal/engine", "-list", ".*"}
	if os.Getenv("ENGINE_SHARD_RACE") != "0" {
		args = []string{"test", "-race", "./internal/engine", "-list", ".*"}
	}
	cmd := exec.Command("go", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go test -list: %w", err)
	}
	var tests []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		// A fuzz target also runs its listed inputs as an ordinary test.
		if !strings.HasPrefix(line, "Test") && !strings.HasPrefix(line, "Fuzz") {
			continue
		}
		if seen[line] {
			return nil, fmt.Errorf("duplicate test name %s", line)
		}
		seen[line] = true
		tests = append(tests, line)
	}
	if len(tests) == 0 {
		return nil, fmt.Errorf("no internal/engine tests found")
	}
	sort.Strings(tests)
	return tests, nil
}

func loadDurations() (map[string]float64, float64, error) {
	path := durationFile
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	durs := map[string]float64{}
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, 0, fmt.Errorf("%s:%d: want '<TestName> <seconds>'", path, lineNo)
		}
		sec, err := strconv.ParseFloat(fields[1], 64)
		if err != nil || sec < 0 {
			return nil, 0, fmt.Errorf("%s:%d: invalid duration %q", path, lineNo, fields[1])
		}
		if _, exists := durs[fields[0]]; exists {
			return nil, 0, fmt.Errorf("%s:%d: duplicate test %s", path, lineNo, fields[0])
		}
		durs[fields[0]] = sec
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	return durs, meanDuration(durs), nil
}

func meanDuration(durs map[string]float64) float64 {
	if len(durs) == 0 {
		return 1
	}
	sum := 0.0
	for _, d := range durs {
		sum += d
	}
	m := sum / float64(len(durs))
	if m < 1 {
		return 1
	}
	return m
}

func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found from %s", wd)
		}
		dir = parent
	}
}

func mustCount(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		fail("shard count must be a positive integer")
	}
	return n
}

func mustIndex(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		fail("shard index must be a non-negative integer")
	}
	return n
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
