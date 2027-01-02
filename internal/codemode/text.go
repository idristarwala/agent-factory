package codemode

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"go.starlark.net/starlark"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	textMaxDocs      = 4096
	textMaxDocBytes  = 16 * 1024
	textMaxVocab     = 4096
	textThemeMaxDims = 128
	textFenceStart   = "<<<UNTRUSTED_DATA>>>"
	textFenceEnd     = "<<<END_UNTRUSTED_DATA>>>"
)

type textModuleValue struct {
	members starlark.StringDict
}

func textModule(state *evalState) starlark.Value {
	return textModuleValue{members: textBuiltins(state)}
}

func (m textModuleValue) String() string        { return "text" }
func (m textModuleValue) Type() string          { return "module" }
func (m textModuleValue) Freeze()               { m.members.Freeze() }
func (m textModuleValue) Truth() starlark.Bool  { return starlark.True }
func (m textModuleValue) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable: text") }
func (m textModuleValue) Attr(name string) (starlark.Value, error) {
	if v, ok := m.members[name]; ok {
		return v, nil
	}
	return nil, nil
}
func (m textModuleValue) AttrNames() []string {
	names := make([]string, 0, len(m.members))
	for name := range m.members {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func textBuiltins(state *evalState) starlark.StringDict {
	return starlark.StringDict{
		"redact_and_fence": starlark.NewBuiltin("redact_and_fence", state.textRedactAndFence),
		"ngram_lift":       starlark.NewBuiltin("ngram_lift", state.textNGramLift),
		"emerging_phrases": starlark.NewBuiltin("emerging_phrases", state.textEmergingPhrases),
		"theme_clusters":   starlark.NewBuiltin("theme_clusters", state.textThemeClusters),
	}
}

// ---------------------------------------------------------------------------
// PII / Secret Guard & Untrusted-Text Fencing
// ---------------------------------------------------------------------------

var (
	textDelimiterPattern = regexp.MustCompile(`(?i)(<\|?(system|assistant|im_start|im_end)\|?>|<<SYS>>|\[INST\]|\[/INST\])`)
	// Extra phone formats beyond internal/redact's default phonePattern:
	// international numbers with spaces (e.g. +44 20 7946 0958) and unseparated
	// 10-digit NANP phone numbers (area & exchange 2-9, avoiding 1xxxxxxxxx Unix timestamps).
	textExtraPhonePattern = regexp.MustCompile(`(?:\+\d{1,3}(?:[\s.\-]\d{2,4}){2,4}\b|\b[2-9]\d{2}[2-9]\d{6}\b)`)
)

func hasUnredactedPIIOrSecret(s string) bool {
	return redact.Text(s) != s || redact.ContainsPII(s) || textExtraPhonePattern.MatchString(s)
}

func sanitizeAndFenceText(s string) string {
	s = redact.PersonalText(redact.Text(s))
	s = textExtraPhonePattern.ReplaceAllString(s, "[redacted]")
	s = textDelimiterPattern.ReplaceAllString(s, "[removed]")
	// Replace any pre-existing fence markers with a visible placeholder in a
	// fixed-point loop so nested markers cannot coalesce into a new marker,
	// then always wrap in a fresh outer fence pair.
	for strings.Contains(s, textFenceStart) || strings.Contains(s, textFenceEnd) {
		s = strings.ReplaceAll(s, textFenceStart, "[removed]")
		s = strings.ReplaceAll(s, textFenceEnd, "[removed]")
	}
	trimmed := strings.TrimSpace(s)
	return textFenceStart + " " + trimmed + " " + textFenceEnd
}

func unwrapFencedText(s string) (string, bool, error) {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, textFenceStart) && strings.HasSuffix(trimmed, textFenceEnd) {
		inner := strings.TrimPrefix(trimmed, textFenceStart)
		inner = strings.TrimSuffix(inner, textFenceEnd)
		if strings.Contains(inner, textFenceStart) || strings.Contains(inner, textFenceEnd) {
			return "", false, fmt.Errorf("text contains nested untrusted fence marker")
		}
		return strings.TrimSpace(inner), true, nil
	}
	if strings.Contains(trimmed, textFenceStart) || strings.Contains(trimmed, textFenceEnd) {
		return "", false, fmt.Errorf("text contains stray untrusted fence marker")
	}
	return trimmed, false, nil
}

func (s *evalState) billedRedactedTexts(v starlark.Value, requireFenced bool) ([]string, error) {
	n, err := patternPoints(v)
	if err != nil {
		return nil, fmt.Errorf("expected a list of strings")
	}
	if err := s.chargePattern(n, 0); err != nil {
		return nil, err
	}
	if n > textMaxDocs {
		return nil, fmt.Errorf("text list longer than %d", textMaxDocs)
	}
	iter := v.(starlark.Iterable).Iterate()
	defer iter.Done()
	var item starlark.Value
	out := make([]string, 0, n)
	totalBytes := 0
	for i := 0; iter.Next(&item); i++ {
		str, ok := starlark.AsString(item)
		if !ok {
			return nil, fmt.Errorf("text item %d must be a string", i)
		}
		if len(str) > textMaxDocBytes {
			return nil, fmt.Errorf("text item %d exceeds %d bytes", i, textMaxDocBytes)
		}
		totalBytes += len(str)
		if err := s.accountBytes(len(str)); err != nil {
			return nil, err
		}
		if hasUnredactedPIIOrSecret(str) {
			return nil, fmt.Errorf("refusing to run text primitive on unredacted text at index %d; redact PII/secrets first", i)
		}
		if textDelimiterPattern.MatchString(str) {
			return nil, fmt.Errorf("refusing to run text primitive on unfenced prompt-delimiter text at index %d", i)
		}
		inner, fenced, fenceErr := unwrapFencedText(str)
		if fenceErr != nil {
			return nil, fmt.Errorf("refusing to run text primitive at index %d: %w", i, fenceErr)
		}
		if requireFenced && !fenced {
			return nil, fmt.Errorf("refusing to run text primitive on unfenced text at index %d; wrap with text.redact_and_fence first", i)
		}
		out = append(out, inner)
	}
	_ = totalBytes
	return out, nil
}

// textRedactAndFence redacts PII/secrets and wraps each document in untrusted-data fences.
func (s *evalState) textRedactAndFence(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var textsVal starlark.Value
	if err := starlark.UnpackArgs("redact_and_fence", args, kwargs, "texts", &textsVal); err != nil {
		return nil, err
	}
	n, err := patternPoints(textsVal)
	if err != nil {
		return nil, fmt.Errorf("expected a list of strings")
	}
	if err := s.chargePattern(n, n*8); err != nil {
		return nil, err
	}
	if n > textMaxDocs {
		return nil, fmt.Errorf("text list longer than %d", textMaxDocs)
	}
	iter := textsVal.(starlark.Iterable).Iterate()
	defer iter.Done()
	var item starlark.Value
	out := make([]any, 0, n)
	for i := 0; iter.Next(&item); i++ {
		str, ok := starlark.AsString(item)
		if !ok {
			return nil, fmt.Errorf("text item %d must be a string", i)
		}
		if len(str) > textMaxDocBytes {
			return nil, fmt.Errorf("text item %d exceeds %d bytes", i, textMaxDocBytes)
		}
		if err := s.accountBytes(len(str)); err != nil {
			return nil, err
		}
		out = append(out, sanitizeAndFenceText(str))
	}
	return toStarlark(out)
}

// ---------------------------------------------------------------------------
// Tokenization & N-Gram Extraction
// ---------------------------------------------------------------------------

var textStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "been": true, "but": true, "by": true, "for": true, "from": true,
	"had": true, "has": true, "have": true, "he": true, "her": true, "his": true,
	"i": true, "in": true, "is": true, "it": true, "its": true, "me": true,
	"my": true, "not": true, "of": true, "on": true, "or": true, "our": true,
	"she": true, "so": true, "that": true, "the": true, "their": true, "them": true,
	"there": true, "they": true, "this": true, "to": true, "was": true, "we": true,
	"were": true, "with": true, "you": true, "your": true, "redacted": true, "removed": true,
}

func tokenizeText(s string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := cur.String()
		cur.Reset()
		if len(tok) >= 2 && !textStopWords[tok] {
			tokens = append(tokens, tok)
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func extractDocNGrams(tokens []string, minN, maxN int) map[string]int {
	counts := map[string]int{}
	for n := minN; n <= maxN; n++ {
		if n <= 0 || len(tokens) < n {
			continue
		}
		for i := 0; i+n <= len(tokens); i++ {
			phrase := strings.Join(tokens[i:i+n], " ")
			counts[phrase]++
		}
	}
	return counts
}

// ---------------------------------------------------------------------------
// 1. Deterministic N-Gram / TF-IDF Lift
// ---------------------------------------------------------------------------

// textNGramLift finds n-gram phrases over-represented in target_texts relative
// to baseline_texts using smoothed lift and TF-IDF weighting.
func (s *evalState) textNGramLift(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var targetVal, baseVal starlark.Value
	minN := 1
	maxN := 2
	minCount := 2
	topK := 20
	requireFenced := false
	if err := starlark.UnpackArgs("ngram_lift", args, kwargs,
		"target_texts", &targetVal,
		"baseline_texts", &baseVal,
		"min_n?", &minN,
		"max_n?", &maxN,
		"min_count?", &minCount,
		"top_k?", &topK,
		"require_fenced?", &requireFenced,
	); err != nil {
		return nil, err
	}
	if minN < 1 || maxN < minN || maxN > 4 {
		return nil, fmt.Errorf("min_n and max_n must satisfy 1 <= min_n <= max_n <= 4")
	}
	if minCount < 1 {
		minCount = 1
	}
	if topK < 1 {
		topK = 10
	}
	targetDocs, err := s.billedRedactedTexts(targetVal, requireFenced)
	if err != nil {
		return nil, err
	}
	baseDocs, err := s.billedRedactedTexts(baseVal, requireFenced)
	if err != nil {
		return nil, err
	}
	if len(targetDocs) == 0 {
		return toStarlark(map[string]any{"phrases": []any{}, "target_docs": 0, "baseline_docs": len(baseDocs)})
	}

	nRange := maxN - minN + 1
	targetDF := map[string]int{}
	targetTF := map[string]int{}
	for _, doc := range targetDocs {
		if s.ctx != nil && s.ctx.Err() != nil {
			return nil, fmt.Errorf("code_mode timeout: %w", s.ctx.Err())
		}
		tokens := tokenizeText(doc)
		if err := s.chargePattern(0, max(1, len(tokens))*nRange*2); err != nil {
			return nil, err
		}
		ng := extractDocNGrams(tokens, minN, maxN)
		for phrase, c := range ng {
			if _, seen := targetDF[phrase]; !seen {
				if err := s.accountBytes(len(phrase) + 48); err != nil {
					return nil, err
				}
			}
			targetDF[phrase]++
			targetTF[phrase] += c
		}
	}
	baseDF := map[string]int{}
	for _, doc := range baseDocs {
		if s.ctx != nil && s.ctx.Err() != nil {
			return nil, fmt.Errorf("code_mode timeout: %w", s.ctx.Err())
		}
		tokens := tokenizeText(doc)
		if err := s.chargePattern(0, max(1, len(tokens))*nRange*2); err != nil {
			return nil, err
		}
		ng := extractDocNGrams(tokens, minN, maxN)
		for phrase := range ng {
			if _, seen := baseDF[phrase]; !seen {
				if err := s.accountBytes(len(phrase) + 48); err != nil {
					return nil, err
				}
			}
			baseDF[phrase]++
		}
	}

	totalDocs := float64(len(targetDocs) + len(baseDocs))
	nt := float64(len(targetDocs))
	nb := float64(len(baseDocs))

	type scoredPhrase struct {
		phrase       string
		targetCount  int
		baseCount    int
		targetRate   float64
		baselineRate float64
		lift         float64
		tfidf        float64
		score        float64
	}
	var scored []scoredPhrase
	for phrase, tdf := range targetDF {
		if tdf < minCount {
			continue
		}
		bdf := baseDF[phrase]
		tRate := float64(tdf) / nt
		bRate := 0.0
		if nb > 0 {
			bRate = float64(bdf) / nb
		}
		// Laplace-smoothed lift so phrases absent from baseline still rank cleanly.
		smoothT := (float64(tdf) + 0.5) / (nt + 1.0)
		smoothB := (float64(bdf) + 0.5) / (nb + 1.0)
		lift := smoothT / smoothB
		idf := math.Log((totalDocs+1.0)/(float64(tdf+bdf)+1.0)) + 1.0
		tfidf := (float64(targetTF[phrase]) / nt) * idf
		scored = append(scored, scoredPhrase{
			phrase:       phrase,
			targetCount:  tdf,
			baseCount:    bdf,
			targetRate:   tRate,
			baselineRate: bRate,
			lift:         lift,
			tfidf:        tfidf,
			score:        math.Log(lift+1e-9) * tfidf,
		})
	}
	sort.Slice(scored, func(i, j int) bool {
		if math.Abs(scored[i].lift-scored[j].lift) > 1e-9 {
			return scored[i].lift > scored[j].lift
		}
		if math.Abs(scored[i].score-scored[j].score) > 1e-9 {
			return scored[i].score > scored[j].score
		}
		return scored[i].phrase < scored[j].phrase
	})
	if len(scored) > topK {
		scored = scored[:topK]
	}
	out := make([]any, len(scored))
	for i, p := range scored {
		out[i] = map[string]any{
			"phrase":         p.phrase,
			"target_count":   p.targetCount,
			"baseline_count": p.baseCount,
			"target_rate":    p.targetRate,
			"baseline_rate":  p.baselineRate,
			"lift":           p.lift,
			"tfidf":          p.tfidf,
			"score":          p.score,
		}
	}
	return toStarlark(map[string]any{
		"phrases":       out,
		"target_docs":   len(targetDocs),
		"baseline_docs": len(baseDocs),
	})
}

// ---------------------------------------------------------------------------
// 2. Emerging Defect-Phrase Change-Point Detection
// ---------------------------------------------------------------------------

// textEmergingPhrases detects phrases whose prevalence rises sharply at a
// chronological change point across timestamped documents.
func (s *evalState) textEmergingPhrases(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var textsVal, timesVal starlark.Value
	minN := 1
	maxN := 2
	minCount := 3
	topK := 10
	alpha := 0.05
	requireFenced := false
	if err := starlark.UnpackArgs("emerging_phrases", args, kwargs,
		"texts", &textsVal,
		"timestamps", &timesVal,
		"min_n?", &minN,
		"max_n?", &maxN,
		"min_count?", &minCount,
		"top_k?", &topK,
		"alpha?", &alpha,
		"require_fenced?", &requireFenced,
	); err != nil {
		return nil, err
	}
	if minN < 1 || maxN < minN || maxN > 4 {
		return nil, fmt.Errorf("min_n and max_n must satisfy 1 <= min_n <= max_n <= 4")
	}
	if math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha >= 1 {
		return nil, fmt.Errorf("alpha must be between 0 and 1")
	}
	if minCount < 2 {
		minCount = 2
	}
	if topK < 1 {
		topK = 10
	}
	docs, err := s.billedRedactedTexts(textsVal, requireFenced)
	if err != nil {
		return nil, err
	}
	tn, err := patternPoints(timesVal)
	if err != nil {
		return nil, fmt.Errorf("timestamps must be a list")
	}
	if tn != len(docs) {
		return nil, fmt.Errorf("texts and timestamps must have the same length")
	}
	convertedTimes, err := newConverter(s.maxAlloc).convert(timesVal, 0)
	if err != nil {
		return nil, err
	}
	rawTimes, ok := convertedTimes.([]any)
	if !ok {
		return nil, fmt.Errorf("timestamps must be a list")
	}
	parsedTimes, err := parseSortableTimestamps(rawTimes)
	if err != nil {
		return nil, err
	}

	type periodBucket struct {
		key     float64
		label   any
		docN    int
		phrases map[string]int
	}
	bucketsByKey := map[float64]*periodBucket{}
	totalDF := map[string]int{}
	nRange := maxN - minN + 1
	for i, doc := range docs {
		if s.ctx != nil && s.ctx.Err() != nil {
			return nil, fmt.Errorf("code_mode timeout: %w", s.ctx.Err())
		}
		tokens := tokenizeText(doc)
		if err := s.chargePattern(0, max(1, len(tokens))*nRange*2); err != nil {
			return nil, err
		}
		pt := parsedTimes[i]
		bucket := bucketsByKey[pt.sortKey]
		if bucket == nil {
			bucket = &periodBucket{key: pt.sortKey, label: pt.label, phrases: map[string]int{}}
			bucketsByKey[pt.sortKey] = bucket
		}
		bucket.docN++
		ng := extractDocNGrams(tokens, minN, maxN)
		for phrase := range ng {
			if _, seen := totalDF[phrase]; !seen {
				if err := s.accountBytes(len(phrase) + 48); err != nil {
					return nil, err
				}
			}
			if _, seen := bucket.phrases[phrase]; !seen {
				if err := s.accountBytes(len(phrase) + 48); err != nil {
					return nil, err
				}
			}
			bucket.phrases[phrase]++
			totalDF[phrase]++
		}
	}
	buckets := make([]*periodBucket, 0, len(bucketsByKey))
	for _, b := range bucketsByKey {
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].key < buckets[j].key })
	if len(buckets) < 2 {
		return toStarlark(map[string]any{"phrases": []any{}, "periods": len(buckets), "tests": 0, "alpha": alpha})
	}

	type emerging struct {
		phrase     string
		changeAt   any
		beforeRate float64
		afterRate  float64
		lift       float64
		zScore     float64
		rawP       float64
		pValue     float64
		totalCount int
	}
	var candidates []emerging
	numTests := 0
	allDocs := len(docs)
	logFact := make([]float64, allDocs+1)
	for i := 1; i <= allDocs; i++ {
		logFact[i] = logFact[i-1] + math.Log(float64(i))
	}
	for phrase, tot := range totalDF {
		if tot < minCount {
			continue
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			return nil, fmt.Errorf("code_mode timeout: %w", s.ctx.Err())
		}
		if err := s.chargePattern(0, len(buckets)); err != nil {
			return nil, err
		}
		bestScore := -1.0
		var best emerging
		cumDocs, cumHits := 0, 0
		termsBilled := 0
		for split := 1; split < len(buckets); split++ {
			cumDocs += buckets[split-1].docN
			cumHits += buckets[split-1].phrases[phrase]
			afterDocs := allDocs - cumDocs
			afterHits := tot - cumHits
			if cumDocs == 0 || afterDocs == 0 || afterHits < minCount {
				continue
			}
			numTests++
			bRate := float64(cumHits) / float64(cumDocs)
			aRate := float64(afterHits) / float64(afterDocs)
			if aRate <= bRate {
				continue
			}
			smoothB := (float64(cumHits) + 0.5) / (float64(cumDocs) + 1.0)
			smoothA := (float64(afterHits) + 0.5) / (float64(afterDocs) + 1.0)
			lift := smoothA / smoothB
			pooled := float64(tot) / float64(allDocs)
			se := math.Sqrt(pooled*(1-pooled)*(1.0/float64(cumDocs)+1.0/float64(afterDocs)) + 1e-12)
			z := (aRate - bRate) / se
			rawP, terms := hypergeomUpperTailTable(logFact, allDocs, tot, afterDocs, afterHits)
			termsBilled += terms
			if termsBilled >= 512 {
				if err := s.chargePattern(0, termsBilled); err != nil {
					return nil, err
				}
				termsBilled = 0
			}
			if bestScore < 0 || rawP < best.rawP || (rawP == best.rawP && z > bestScore) {
				bestScore = z
				best = emerging{
					phrase:     phrase,
					changeAt:   buckets[split].label,
					beforeRate: bRate,
					afterRate:  aRate,
					lift:       lift,
					zScore:     z,
					rawP:       rawP,
					totalCount: tot,
				}
			}
		}
		if termsBilled > 0 {
			if err := s.chargePattern(0, termsBilled); err != nil {
				return nil, err
			}
		}
		if bestScore > 0 {
			candidates = append(candidates, best)
		}
	}
	var results []emerging
	testCount := max(1, numTests)
	for _, c := range candidates {
		c.pValue = math.Min(1.0, c.rawP*float64(testCount))
		if c.pValue <= alpha {
			results = append(results, c)
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if math.Abs(results[i].pValue-results[j].pValue) > 1e-12 {
			return results[i].pValue < results[j].pValue
		}
		if math.Abs(results[i].zScore-results[j].zScore) > 1e-9 {
			return results[i].zScore > results[j].zScore
		}
		if math.Abs(results[i].lift-results[j].lift) > 1e-9 {
			return results[i].lift > results[j].lift
		}
		return results[i].phrase < results[j].phrase
	})
	if len(results) > topK {
		results = results[:topK]
	}
	out := make([]any, len(results))
	for i, r := range results {
		out[i] = map[string]any{
			"phrase":      r.phrase,
			"change_at":   r.changeAt,
			"before_rate": r.beforeRate,
			"after_rate":  r.afterRate,
			"lift":        r.lift,
			"z_score":     r.zScore,
			"raw_p_value": r.rawP,
			"p_value":     r.pValue,
			"total_count": r.totalCount,
		}
	}
	return toStarlark(map[string]any{
		"phrases": out,
		"periods": len(buckets),
		"tests":   numTests,
		"alpha":   alpha,
	})
}

// ---------------------------------------------------------------------------
// 3. Deterministic Theme Clustering (Embedder or TF-IDF fallback)
// ---------------------------------------------------------------------------

// textThemeClusters groups related texts deterministically for a fixed seed,
// using Limits.Embedder when provided or L2-normalized TF-IDF vectors otherwise.
func (s *evalState) textThemeClusters(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var textsVal starlark.Value
	k := 3
	seed := int64(42)
	topTerms := 5
	requireFenced := false
	if err := starlark.UnpackArgs("theme_clusters", args, kwargs,
		"texts", &textsVal,
		"k?", &k,
		"seed?", &seed,
		"top_terms?", &topTerms,
		"require_fenced?", &requireFenced,
	); err != nil {
		return nil, err
	}
	docs, err := s.billedRedactedTexts(textsVal, requireFenced)
	if err != nil {
		return nil, err
	}
	n := len(docs)
	if n == 0 {
		return toStarlark(map[string]any{"assignments": []any{}, "clusters": []any{}, "source": "empty"})
	}
	if k < 1 || k > n || k > retailMaxK {
		return nil, fmt.Errorf("k must be between 1 and min(len(texts), %d)", retailMaxK)
	}
	if topTerms < 1 {
		topTerms = 3
	}
	docTokens := make([][]string, n)
	for i, doc := range docs {
		if s.ctx != nil && s.ctx.Err() != nil {
			return nil, fmt.Errorf("code_mode timeout: %w", s.ctx.Err())
		}
		docTokens[i] = tokenizeText(doc)
	}

	const kmeansMaxIter = 50
	var vecs [][]float64
	dims := 0
	source := "tfidf"
	if s.embedder != nil {
		emb, err := s.embedder(s.ctx, docs)
		if err != nil {
			return nil, fmt.Errorf("theme_clusters embedder: %w", err)
		}
		if len(emb) != n || len(emb[0]) == 0 {
			return nil, fmt.Errorf("theme_clusters embedder returned invalid matrix")
		}
		dims = len(emb[0])
		if err := s.accountBytes(n * dims * 8); err != nil {
			return nil, err
		}
		if err := s.chargePattern(0, n*k*dims*kmeansMaxIter); err != nil {
			return nil, err
		}
		vecs = make([][]float64, n)
		for i, row := range emb {
			if len(row) != dims {
				return nil, fmt.Errorf("theme_clusters embedder returned inconsistent dimensions")
			}
			for _, v := range row {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return nil, fmt.Errorf("theme_clusters embedder returned non-finite value")
				}
			}
			vecs[i] = l2Normalize(row)
		}
		source = "embedder"
	} else {
		vecs, dims = buildTFIDFMatrix(docTokens, textThemeMaxDims)
		if err := s.accountBytes(n * dims * 8); err != nil {
			return nil, err
		}
		if err := s.chargePattern(0, n*k*dims*kmeansMaxIter); err != nil {
			return nil, err
		}
	}

	assignments, _, inertia, err := runKMeans(s.ctx, vecs, dims, k, seed, kmeansMaxIter)
	if err != nil {
		return nil, err
	}
	clusterDocs := make([][]int, k)
	for i, c := range assignments {
		clusterDocs[c] = append(clusterDocs[c], i)
	}
	clustersOut := make([]any, k)
	for c := 0; c < k; c++ {
		termCounts := map[string]int{}
		for _, docIdx := range clusterDocs[c] {
			seen := map[string]bool{}
			for _, tok := range docTokens[docIdx] {
				if !seen[tok] {
					seen[tok] = true
					termCounts[tok]++
				}
			}
		}
		type tc struct {
			term  string
			count int
		}
		terms := make([]tc, 0, len(termCounts))
		for t, cnt := range termCounts {
			terms = append(terms, tc{term: t, count: cnt})
		}
		sort.Slice(terms, func(i, j int) bool {
			if terms[i].count != terms[j].count {
				return terms[i].count > terms[j].count
			}
			return terms[i].term < terms[j].term
		})
		if len(terms) > topTerms {
			terms = terms[:topTerms]
		}
		topList := make([]any, len(terms))
		for i, t := range terms {
			topList[i] = t.term
		}
		members := make([]any, len(clusterDocs[c]))
		for i, idx := range clusterDocs[c] {
			members[i] = idx
		}
		clustersOut[c] = map[string]any{
			"cluster":   c,
			"size":      len(clusterDocs[c]),
			"members":   members,
			"top_terms": topList,
		}
	}
	assignOut := make([]any, n)
	for i, a := range assignments {
		assignOut[i] = a
	}
	return toStarlark(map[string]any{
		"assignments": assignOut,
		"clusters":    clustersOut,
		"inertia":     inertia,
		"source":      source,
	})
}

func buildTFIDFMatrix(docTokens [][]string, maxDims int) ([][]float64, int) {
	n := len(docTokens)
	df := map[string]int{}
	for _, toks := range docTokens {
		seen := map[string]bool{}
		for _, tok := range toks {
			if !seen[tok] {
				seen[tok] = true
				df[tok]++
			}
		}
	}
	type vocabItem struct {
		term string
		df   int
	}
	vocab := make([]vocabItem, 0, len(df))
	for term, c := range df {
		vocab = append(vocab, vocabItem{term: term, df: c})
	}
	sort.Slice(vocab, func(i, j int) bool {
		if vocab[i].df != vocab[j].df {
			return vocab[i].df > vocab[j].df
		}
		return vocab[i].term < vocab[j].term
	})
	if len(vocab) > maxDims {
		vocab = vocab[:maxDims]
	}
	if len(vocab) == 0 {
		out := make([][]float64, n)
		for i := range out {
			out[i] = []float64{0}
		}
		return out, 1
	}
	termIdx := make(map[string]int, len(vocab))
	idf := make([]float64, len(vocab))
	for i, v := range vocab {
		termIdx[v.term] = i
		idf[i] = math.Log((float64(n)+1.0)/(float64(v.df)+1.0)) + 1.0
	}
	dims := len(vocab)
	out := make([][]float64, n)
	for i, toks := range docTokens {
		vec := make([]float64, dims)
		for _, tok := range toks {
			if idx, ok := termIdx[tok]; ok {
				vec[idx] += 1.0
			}
		}
		for d := 0; d < dims; d++ {
			if vec[d] > 0 {
				vec[d] *= idf[d]
			}
		}
		out[i] = l2Normalize(vec)
	}
	return out, dims
}

func l2Normalize(v []float64) []float64 {
	norm := 0.0
	for _, x := range v {
		norm += x * x
	}
	out := make([]float64, len(v))
	if norm <= 1e-18 {
		return out
	}
	inv := 1.0 / math.Sqrt(norm)
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

type parsedTimestamp struct {
	sortKey float64
	label   any
}

var textDateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02",
	"2006/01/02",
}

func parseSortableTimestamps(raw []any) ([]parsedTimestamp, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]parsedTimestamp, len(raw))
	mode := "" // "number" or "date"
	for i, item := range raw {
		if num, ok := toFloatAny(item); ok {
			if mode == "" {
				mode = "number"
			} else if mode != "number" {
				return nil, fmt.Errorf("timestamps must not mix numbers and date strings (at index %d)", i)
			}
			out[i] = parsedTimestamp{sortKey: num, label: item}
			continue
		}
		str, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("timestamp at index %d must be a number or date string", i)
		}
		if mode == "" {
			mode = "date"
		} else if mode != "date" {
			return nil, fmt.Errorf("timestamps must not mix numbers and date strings (at index %d)", i)
		}
		trimmed := strings.TrimSpace(str)
		var parsed time.Time
		var matched bool
		for _, layout := range textDateLayouts {
			if t, err := time.Parse(layout, trimmed); err == nil {
				parsed = t.UTC()
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("unparseable timestamp %q at index %d", str, i)
		}
		out[i] = parsedTimestamp{sortKey: float64(parsed.UnixNano()), label: trimmed}
	}
	return out, nil
}

// hypergeomUpperTailTable returns the exact one-sided Fisher/hypergeometric
// p-value P(X >= k) using a precomputed log-factorial table, stopping once
// tail terms become negligible, along with the number of terms evaluated.
func hypergeomUpperTailTable(logFact []float64, N, K, n, k int) (float64, int) {
	if k <= 0 {
		return 1.0, 1
	}
	maxX := K
	if n < maxX {
		maxX = n
	}
	if k > maxX {
		return 0.0, 1
	}
	logChooseT := func(a, b int) float64 {
		if b < 0 || b > a {
			return math.Inf(-1)
		}
		return logFact[a] - logFact[b] - logFact[a-b]
	}
	logDenom := logChooseT(N, n)
	sum := 0.0
	terms := 0
	for x := k; x <= maxX; x++ {
		if n-x > N-K {
			continue
		}
		terms++
		term := math.Exp(logChooseT(K, x) + logChooseT(N-K, n-x) - logDenom)
		sum += term
		if sum > 0 && term < 1e-15*sum {
			break
		}
	}
	if sum > 1.0 {
		sum = 1.0
	}
	if sum < 0.0 {
		sum = 0.0
	}
	return sum, max(1, terms)
}
