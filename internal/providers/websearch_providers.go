package providers

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// maxSearches limits how often a model searches for one question, where the
// provider offers a limit.
const maxSearches = 3

// List prices per search. OpenRouter's is for Exa, the engine the request names.
const (
	claudeSearchUSD = 0.01
	openaiSearchUSD = 0.01
	xaiSearchUSD    = 0.005
	routerSearchUSD = 0.007
)

// source returns the position of a page in the list, adding it when it is new.
// Anything but a web link is refused with -1.
func (w *WebSearch) source(link, title string) int {
	parsed, err := url.Parse(link)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return -1
	}
	// xAI gives the number of the citation as its title.
	if strings.Trim(title, "0123456789") == "" {
		title = parsed.Hostname()
	}
	for i, known := range w.Sources {
		if known.URL == link {
			return i
		}
	}
	w.Sources = append(w.Sources, WebSource{URL: link, Title: title})
	return len(w.Sources) - 1
}

// cite ties the passage that ends at a position to a source.
func (w *WebSearch) cite(end int, passage string, source int) {
	if source < 0 {
		return
	}
	if n := len(w.Citations); n > 0 && w.Citations[n-1].End == end {
		for _, known := range w.Citations[n-1].Sources {
			if known == source {
				return
			}
		}
		w.Citations[n-1].Sources = append(w.Citations[n-1].Sources, source)
		return
	}
	w.Citations = append(w.Citations, WebCitation{End: end, Text: passage, Sources: []int{source}})
}

// maxPauses limits how often a search that Claude paused is continued.
const maxPauses = 3

// continueSearch sends a paused turn back to Claude and returns the finished
// answer with the cost of every part. A turn that does not finish is an error,
// because half an answer can mislead.
func (p *httpProvider) continueSearch(ctx context.Context, req Request, prompt string, part Response, raw []byte) (Response, error) {
	var doc struct {
		Content []json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(raw, &doc)
	part.Usage.ToolUSD = claudeSearchFee(raw)
	if req.pauses >= maxPauses {
		return Response{Usage: part.Usage}, &ProviderError{Kind: ErrInvalid, Message: "the web search did not finish"}
	}
	req.pauses++
	req.paused = append(append([]json.RawMessage{}, req.paused...), doc.Content...)
	out, err := p.completeOnce(ctx, req, prompt, false)
	out.Usage = addUsage(part.Usage, out.Usage)
	return out, err
}

func claudeSearchFee(raw []byte) float64 {
	var doc struct {
		Usage struct {
			ServerToolUse struct {
				WebSearchRequests int `json:"web_search_requests"`
			} `json:"server_tool_use"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(raw, &doc)
	return claudeSearchUSD * float64(doc.Usage.ServerToolUse.WebSearchRequests)
}

// extractClaudeSearch joins the text blocks as Claude wrote them: it splits a
// sentence wherever a citation starts or ends. What it wrote before a pause
// comes first.
func extractClaudeSearch(out *Response, paused []json.RawMessage, raw []byte) {
	var doc struct {
		Content []json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	search := &WebSearch{}
	var text strings.Builder
	for _, item := range append(append([]json.RawMessage{}, paused...), doc.Content...) {
		var block struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			Name  string `json:"name"`
			Input struct {
				Query string `json:"query"`
			} `json:"input"`
			Citations []struct {
				URL   string `json:"url"`
				Title string `json:"title"`
			} `json:"citations"`
		}
		if json.Unmarshal(item, &block) != nil {
			continue
		}
		switch block.Type {
		case "server_tool_use":
			if block.Name == "web_search" && block.Input.Query != "" {
				search.Queries = append(search.Queries, block.Input.Query)
			}
			// What comes after a search is a new passage.
			if text.Len() > 0 {
				text.WriteString("\n")
			}
		case "text":
			text.WriteString(block.Text)
			for _, cite := range block.Citations {
				search.cite(text.Len(), block.Text, search.source(cite.URL, cite.Title))
			}
		}
	}
	out.Text, out.Search = text.String(), search
	out.Usage.ToolUSD = claudeSearchFee(raw)
}

type urlCitation struct {
	Type  string `json:"type"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

func extractResponsesSearch(out *Response, raw []byte, xai bool) {
	var doc struct {
		Output []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
			Action struct {
				Type    string   `json:"type"`
				Query   string   `json:"query"`
				Queries []string `json:"queries"`
			} `json:"action"`
			Content []struct {
				Annotations []urlCitation `json:"annotations"`
			} `json:"content"`
		} `json:"output"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	search, calls := &WebSearch{}, 0
	var cited []urlCitation
	for _, item := range doc.Output {
		if item.Type == "web_search_call" && item.Status != "failed" {
			// OpenAI bills searches, and xAI also bills the pages it opens.
			if xai || item.Action.Type == "search" || item.Action.Type == "" {
				calls++
			}
			if len(item.Action.Queries) == 0 && item.Action.Query != "" {
				item.Action.Queries = []string{item.Action.Query}
			}
			search.Queries = append(search.Queries, item.Action.Queries...)
		}
		for _, part := range item.Content {
			cited = append(cited, part.Annotations...)
		}
	}
	out.Text, out.Search = citeLinks(out.Text, search, cited), search
	out.Usage.ToolUSD = openaiSearchUSD * float64(calls)
	if xai {
		out.Usage.ToolUSD = xaiSearchUSD * float64(calls)
	}
}

func extractRouterSearch(out *Response, raw []byte) {
	var doc struct {
		Choices []struct {
			Message struct {
				Annotations []struct {
					Type     string      `json:"type"`
					Citation urlCitation `json:"url_citation"`
				} `json:"annotations"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Choices) == 0 {
		return
	}
	search := &WebSearch{}
	var cited []urlCitation
	for _, note := range doc.Choices[0].Message.Annotations {
		note.Citation.Type = note.Type
		cited = append(cited, note.Citation)
	}
	out.Text, out.Search = citeLinks(out.Text, search, cited), search
	// OpenRouter does not say whether the cost it reports includes the search.
	// Counting the fee twice is safer than letting it slip past the limit.
	out.Usage.ToolUSD = routerSearchUSD
}

// citeLink is how these models cite inside the text: [title](link), with a
// number as [[1]](link), and sometimes in round brackets.
var citeLink = regexp.MustCompile(`[ \t]*(\(\[[^\[\]\n]*\]\((https?://[^\s()]+)\)\)|\[\[[^\[\]\n]*\]\]\((https?://[^\s()]+)\)|\[[^\[\]\n]*\]\((https?://[^\s()]+)\))`)

// citeLinks turns the links a provider vouches for into citations and takes
// them out of the text. A link that it does not list as a source stays text, so
// a made-up address never becomes a citation.
func citeLinks(text string, search *WebSearch, cited []urlCitation) string {
	for _, note := range cited {
		if note.Type == "url_citation" {
			search.source(note.URL, note.Title)
		}
	}
	var out strings.Builder
	from, passage := 0, 0
	for _, at := range citeLink.FindAllStringSubmatchIndex(text, -1) {
		link := ""
		for group := 2; group <= 4; group++ {
			if at[2*group] >= 0 {
				link = text[at[2*group]:at[2*group+1]]
			}
		}
		source := -1
		for i, known := range search.Sources {
			if known.URL == link {
				source = i
			}
		}
		if source < 0 {
			continue
		}
		out.WriteString(text[from:at[0]])
		from = at[1]
		claim := out.String()[passage:]
		if cut := strings.LastIndex(strings.TrimRight(claim, "\n"), "\n"); cut >= 0 {
			claim = claim[cut+1:]
		}
		search.cite(out.Len(), strings.TrimLeft(strings.TrimSpace(claim), ".,; "), source)
		passage = out.Len()
	}
	out.WriteString(text[from:])
	return out.String()
}
