package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/idristarwala/agent-factory/internal/forecast"
)

func runForecast(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("forecast", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tool := fs.String("tool", forecast.ToolForecastSeries, "forecast tool name")
	input := fs.String("input", "", "JSON arguments file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *input == "" {
		fmt.Fprintln(stderr, "forecast requires --input FILE")
		return 2
	}
	raw, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	got, err := forecast.Handle(*tool, payload)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(got); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
