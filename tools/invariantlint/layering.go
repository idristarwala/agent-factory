package main

import (
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
)

var layering = &analysis.Analyzer{
	Name: "layering",
	Doc:  "packages in internal/ import only the packages that the table allows",
	Run:  runLayering,
}

// allowedImports is the one list of which internal packages may import which.
// A new import is added here in the same pull request, so the reviewer sees it.
//
// Three rules stay true whatever is added, and TestLayeringTable checks them:
// only api, worker, and the packages that run examples import engine, nothing
// imports api, and store imports neither of them nor any package above it.
var allowedImports = map[string]string{
	"actions":     "canonical clock errs governance ids lessons model obs store target",
	"addons":      "canonical checks egress model",
	"affinity":    "learning",
	"answerkey":   "",
	"api":         "auth confine domains engine errs learning model obs openapi reports store streams",
	"auth":        "",
	"bizvalue":    "answerkey economics",
	"canonical":   "",
	"causal":      "learning regress worklimit",
	"changepoint": "",
	"checks":      "obs predicate",
	"clock":       "",
	"codemode":    "causal learning obs rca timeseries worklimit",
	"confine":     "errs",
	"decide":      "canonical checks clock confine done egress errs governance ids learning model obs observe predicate redact store",
	"discovery":   "changepoint checks codemode economics ids learning model obs predicate providers redact source",
	"domains":     "checks done egress forecast model source supply",
	"domaintest":  "domains engine model providers",
	"done":        "model",
	"economics":   "",
	"egress":      "",
	"elasticity":  "regress",
	"engine":      "actions addons auth bizvalue canonical causal checks clock codemode confine decide discovery domains done economics egress errs evaluator forecast governance ids investigate learning lessons llm mcp model obs observe predicate providers publicbench rca redact rollout runtime scorecard secrets source steward store streams supply target timeseries untrusted worklimit pkg/target",
	"errs":        "",
	"eval":        "answerkey clock domains engine learning model providers source",
	"evaluator":   "model",
	"forecast":    "changepoint",
	"governance":  "auth canonical clock errs ids learning model obs providers redact store",
	"ids":         "",
	"images":      "egress ids model",
	"investigate": "affinity answerkey causal codemode discovery economics elasticity obs optimize providers rca redact source timeseries untrusted worklimit",
	"learning":    "errs model predicate",
	"lessons":     "checks clock discovery errs governance ids images learning model obs predicate providers redact replication runtime source steward store target",
	"llm":         "",
	"mcp":         "confine egress obs providers secrets",
	"model":       "checks",
	"obs":         "redact",
	"obs/obstest": "obs",
	"observe":     "canonical clock codemode done egress errs governance ids images model obs providers source steward store",
	"openapi":     "model",
	"optimize":    "economics",
	"predicate":   "",
	"providers":   "errs model obs redact untrusted",
	"publicbench": "",
	"quickstart":  "domains engine examples model providers source",
	"rca":         "worklimit",
	"redact":      "",
	"regress":     "learning",
	"replication": "",
	"reports":     "model",
	"rollout":     "causal model optimize",
	"runtime":     "canonical checks clock codemode domains errs forecast governance ids images learning llm mcp model obs providers redact store untrusted",
	"scorecard":   "confine errs",
	"secrets":     "egress redact",
	"source":      "egress model obs untrusted",
	"steward":     "canonical clock domains errs ids images learning model obs providers redact",
	"store":       "canonical clock egress errs ids model obs redact secrets",
	"streams":     "model obs store",
	"supply":      "",
	"target":      "",
	"timeseries":  "changepoint",
	"untrusted":   "redact",
	"webui":       "",
	"worker":      "engine model obs store",
	"worklimit":   "",
}

func runLayering(pass *analysis.Pass) (any, error) {
	path := localPath(pass.Pkg)
	if !strings.HasPrefix(path, "internal/") {
		return nil, nil
	}
	name := strings.TrimPrefix(path, "internal/")
	r := newReporter(pass)
	allowed, listed := allowedImports[name]
	for _, file := range pass.Files {
		if !listed {
			r.report(file.Name.Pos(), "add %s to allowedImports in tools/invariantlint/layering.go", path)
			continue
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil || !strings.HasPrefix(imported, modulePath) {
				continue
			}
			short := strings.TrimPrefix(strings.TrimPrefix(imported, modulePath), "internal/")
			if !contains(strings.Fields(allowed), short) {
				r.report(spec.Pos(), "%s must not import %s; allowedImports in tools/invariantlint/layering.go lists what it may import", path, imported)
			}
		}
	}
	return nil, nil
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}
