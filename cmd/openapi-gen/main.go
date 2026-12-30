package main

import (
	"fmt"
	"os"
	"regexp"

	"github.com/idristarwala/agent-factory/internal/openapi"
)

func main() {
	raw, err := os.ReadFile("internal/api/routes.go")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	re := regexp.MustCompile(`\{"(GET|POST|PUT|DELETE|HEAD)", "([^"]+)"\}`)
	matches := re.FindAllStringSubmatch(string(raw), -1)
	routes := make([]openapi.Route, 0, len(matches))
	for _, match := range matches {
		routes = append(routes, openapi.Route{Method: match[1], Path: match[2]})
	}
	if len(routes) < 90 {
		fmt.Fprintf(os.Stderr, "expected full route catalog, got %d\n", len(routes))
		os.Exit(1)
	}
	doc, err := openapi.Generate(routes)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile("internal/openapi/openapi.json", doc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote internal/openapi/openapi.json with %d operations\n", len(routes))
}
