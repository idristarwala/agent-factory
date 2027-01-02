package engine

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	toolWikiIngest = "ingest_wiki_source"
	toolWikiGetSrc = "get_wiki_source"
	toolWikiPut    = "put_wiki_page"
	toolWikiGet    = "get_wiki_page"
	toolWikiList   = "list_wiki_pages"
	toolWikiLint   = "lint_wiki_page"
	toolWikiAnswer = "wiki_answer"
)

func wikiMCPTools() []map[string]any {
	return []map[string]any{
		{"name": toolWikiIngest, "description": "Store an immutable content-hashed raw wiki source.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}, "kind": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}, "id": map[string]any{"type": "string"}}, "required": []any{"domain_id", "content"}}},
		{"name": toolWikiGetSrc, "description": "Read one immutable raw wiki source.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}},
		{"name": "modify_wiki_source", "description": "Refused: raw wiki sources cannot be modified.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}, "required": []any{"id"}}},
		{"name": toolWikiPut, "description": "Create or update a wiki summary page and run citation lint.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"}, "id": map[string]any{"type": "string"}}, "required": []any{"domain_id", "path", "body"}}},
		{"name": toolWikiGet, "description": "Read one wiki page.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}},
		{"name": toolWikiList, "description": "List wiki pages for a domain.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}}}},
		{"name": toolWikiLint, "description": "Lint a wiki page for uncited or mismatched numbers, dates, and names.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}},
		{"name": toolWikiAnswer, "description": "Answer from wiki pages, pull cited raw sources, and mark flagged claims unverified.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}, "page_ids": map[string]any{"type": "array"}, "question": map[string]any{"type": "string"}}, "required": []any{"domain_id"}}},
	}
}

func wikiArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(raw))
	if text == "<nil>" {
		return ""
	}
	return text
}

func (f *Factory) callWikiMCP(actorID, name string, args map[string]any) (any, error) {
	var payload any
	var err error
	switch name {
	case toolWikiIngest:
		payload, err = f.IngestWikiSource(WikiSourceInput{
			ID: wikiArg(args, "id"), DomainID: wikiArg(args, "domain_id"), Kind: wikiArg(args, "kind"),
			Title: wikiArg(args, "title"), Content: wikiArg(args, "content"), ActorID: actorID,
		})
	case toolWikiGetSrc:
		payload, err = f.GetWikiSource(wikiArg(args, "id"))
	case "modify_wiki_source":
		err = f.ModifyWikiSource(wikiArg(args, "id"), wikiArg(args, "content"))
	case toolWikiPut:
		var page model.WikiPage
		var lint model.WikiLintResult
		page, lint, err = f.PutWikiPage(WikiPageInput{
			ID: wikiArg(args, "id"), DomainID: wikiArg(args, "domain_id"), Path: wikiArg(args, "path"),
			Title: wikiArg(args, "title"), Body: wikiArg(args, "body"), ActorID: actorID,
		})
		payload = map[string]any{"page": page, "lint": lint}
	case toolWikiGet:
		payload, err = f.GetWikiPage(wikiArg(args, "id"))
	case toolWikiList:
		payload, err = f.ListWikiPages(wikiArg(args, "domain_id"))
	case toolWikiLint:
		payload, err = f.LintWikiPage(wikiArg(args, "id"))
	case toolWikiAnswer:
		var ids []string
		if raw, ok := args["page_ids"].([]any); ok {
			for _, item := range raw {
				ids = append(ids, fmt.Sprint(item))
			}
		}
		payload, err = f.WikiAnswer(WikiAnswerInput{DomainID: wikiArg(args, "domain_id"), PageIDs: ids, Question: wikiArg(args, "question")})
	default:
		return nil, fmt.Errorf("unknown tool %s", name)
	}
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(payload)
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(body)}}}, nil
}

func (f *Factory) wikiBuiltinTools() []registeredTool {
	return []registeredTool{
		builtinTool(toolWikiIngest, "Store an immutable content-hashed raw wiki source.", map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}, "kind": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}}, "required": []any{"domain_id", "content"}}),
		builtinTool(toolWikiGetSrc, "Read one immutable raw wiki source.", map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}),
		builtinTool(toolWikiPut, "Create or update a cited wiki summary page.", map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"}}, "required": []any{"domain_id", "path", "body"}}),
		builtinTool(toolWikiGet, "Read one wiki summary page.", map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}),
		builtinTool(toolWikiList, "List wiki pages for a domain.", map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}}}),
		builtinTool(toolWikiLint, "Lint wiki citations for numbers, dates, and names.", map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}),
		builtinTool(toolWikiAnswer, "Answer from wiki pages and cited raw sources.", map[string]any{"type": "object", "properties": map[string]any{"domain_id": map[string]any{"type": "string"}, "question": map[string]any{"type": "string"}}, "required": []any{"domain_id"}}),
	}
}

func (f *Factory) handleWikiTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	switch name {
	case toolWikiIngest, toolWikiGetSrc, toolWikiPut, toolWikiGet, toolWikiList, toolWikiLint, toolWikiAnswer, "modify_wiki_source":
	default:
		return nil, false, nil
	}
	if (name == toolWikiIngest || name == toolWikiPut) && f.readTheWeb(c) {
		return nil, true, errWebNotRemembered
	}
	if asked := wikiArg(args, "domain_id"); asked != "" && asked != d.ID {
		return nil, true, f.refuse("wiki", "a case can use only its own domain's wiki")
	}
	args["domain_id"] = d.ID
	if id := wikiArg(args, "id"); id != "" {
		var err error
		switch name {
		case toolWikiGetSrc, "modify_wiki_source":
			err = f.requireWikiSourceDomain(id, d.ID)
		case toolWikiGet, toolWikiLint:
			err = f.requireWikiPageDomain(id, d.ID)
		}
		if err != nil {
			return nil, true, err
		}
	}
	result, err := f.callWikiMCP(c.ID, name, args)
	return result, true, err
}

func wikiMemoryPath(page model.WikiPage) string {
	path := strings.TrimPrefix(page.Path, "/")
	return "/memories/wiki/" + path
}

func wikiSourceMemoryPath(src model.WikiSource) string {
	return "/memories/sources/" + src.ID
}
