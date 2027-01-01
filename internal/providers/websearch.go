package providers

import (
	"encoding/json"
	"net/url"
	"strings"
	"unicode/utf8"
)

// WebSearch is what a provider's own web search returned with an answer.
type WebSearch struct {
	// Queries are the searches the model ran.
	Queries []string `json:"queries,omitempty"`
	// SuggestionsHTML must be shown wherever a Google-grounded answer is shown.
	SuggestionsHTML string        `json:"suggestions_html,omitempty"`
	Sources         []WebSource   `json:"sources,omitempty"`
	Citations       []WebCitation `json:"citations,omitempty"`
}

type WebSource struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// WebCitation ties a passage of Response.Text to the sources behind it. End is
// the byte offset in Response.Text where the passage ends.
type WebCitation struct {
	End     int    `json:"end"`
	Text    string `json:"text,omitempty"`
	Sources []int  `json:"sources"`
}

type webSearcher interface{ SupportsWebSearch() bool }

// SupportsWebSearch reports whether a provider can answer with Request.WebSearch.
func SupportsWebSearch(p Provider) bool {
	s, ok := p.(webSearcher)
	return ok && s.SupportsWebSearch()
}

func (p *httpProvider) SupportsWebSearch() bool { return p.searcher() != "" }

// searcher names whose web search a provider uses, or nothing when it has none.
func (p *httpProvider) searcher() string {
	switch {
	case p.kind == "gemini", p.kind == "anthropic":
		return p.kind
	case p.name == "openai" && gptFrom(p.model, 5, 0), p.name == "xai":
		return p.name
	}
	if link, err := url.Parse(p.base); err == nil && link.Hostname() == "openrouter.ai" {
		return "openrouter"
	}
	return ""
}

// attachSearch reads the sources behind a web answer and what the search cost.
func (p *httpProvider) attachSearch(out *Response, req Request, raw []byte) {
	switch p.searcher() {
	case "gemini":
		out.Search = extractGeminiSearch(raw)
		out.Usage.ToolUSD = geminiSearchFee(p.model, out.Search)
	case "anthropic":
		extractClaudeSearch(out, req.paused, raw)
	case "openrouter":
		extractRouterSearch(out, raw)
	default:
		extractResponsesSearch(out, raw, p.name == "xai")
	}
}

func (p *httpProvider) refuseWebSearch(req Request) error {
	if !req.WebSearch || p.SupportsWebSearch() {
		return nil
	}
	return &ProviderError{Kind: ErrInvalid, Message: "web search is not available for provider " + p.name}
}

// Google bills Gemini 3 and newer per search, and older models per grounded prompt.
const (
	geminiSearchUSD         = 0.014
	geminiGroundedPromptUSD = 0.035
)

func geminiSearchFee(model string, search *WebSearch) float64 {
	if search == nil || len(search.Queries) == 0 {
		return 0
	}
	name := strings.ToLower(model[strings.LastIndex(model, "/")+1:])
	if strings.HasPrefix(name, "gemini-2") || strings.HasPrefix(name, "gemini-1") {
		return geminiGroundedPromptUSD
	}
	return geminiSearchUSD * float64(len(search.Queries))
}

func extractGeminiSearch(raw []byte) *WebSearch {
	var doc struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    *string `json:"text"`
					Thought bool    `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
			GroundingMetadata struct {
				WebSearchQueries []string `json:"webSearchQueries"`
				SearchEntryPoint struct {
					RenderedContent string `json:"renderedContent"`
				} `json:"searchEntryPoint"`
				GroundingChunks []struct {
					Web struct {
						URI   string `json:"uri"`
						Title string `json:"title"`
					} `json:"web"`
				} `json:"groundingChunks"`
				GroundingSupports []struct {
					Segment struct {
						PartIndex int    `json:"partIndex"`
						EndIndex  int    `json:"endIndex"`
						Text      string `json:"text"`
					} `json:"segment"`
					GroundingChunkIndices []int `json:"groundingChunkIndices"`
				} `json:"groundingSupports"`
			} `json:"groundingMetadata"`
		} `json:"candidates"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Candidates) == 0 {
		return nil
	}
	cand := doc.Candidates[0]
	meta := cand.GroundingMetadata
	out := &WebSearch{SuggestionsHTML: meta.SearchEntryPoint.RenderedContent}
	for _, query := range meta.WebSearchQueries {
		if strings.TrimSpace(query) != "" {
			out.Queries = append(out.Queries, query)
		}
	}
	// Chunks without a usable link are dropped, so citations are renumbered.
	kept := map[int]int{}
	for i, chunk := range meta.GroundingChunks {
		if link, err := url.Parse(chunk.Web.URI); err != nil || link.Host == "" || (link.Scheme != "https" && link.Scheme != "http") {
			continue
		}
		kept[i] = len(out.Sources)
		out.Sources = append(out.Sources, WebSource{URL: chunk.Web.URI, Title: chunk.Web.Title})
	}
	// Google counts UTF-8 bytes inside one part. extractChat joins the visible
	// parts with a newline.
	starts, texts, length := map[int]int{}, map[int]string{}, 0
	for i, part := range cand.Content.Parts {
		if part.Text == nil || part.Thought {
			continue
		}
		starts[i], texts[i] = length, *part.Text
		length += len(*part.Text) + 1
	}
	for _, support := range meta.GroundingSupports {
		text, ok := texts[support.Segment.PartIndex]
		end := support.Segment.EndIndex
		if !ok || end <= 0 || end > len(text) || (end < len(text) && !utf8.RuneStart(text[end])) {
			continue
		}
		cite := WebCitation{End: starts[support.Segment.PartIndex] + end, Text: support.Segment.Text}
		for _, index := range support.GroundingChunkIndices {
			if at, ok := kept[index]; ok {
				cite.Sources = append(cite.Sources, at)
			}
		}
		if len(cite.Sources) > 0 {
			out.Citations = append(out.Citations, cite)
		}
	}
	return out
}
